# 배포 가이드

Rocky Linux 10 호스트에서 elwatch를 rootful podman quadlet으로 실행하는 방법이다 (ADR 0004 참고). 컨테이너 프로세스는 UID/GID 10001로 동작하고, 호스트 `systemd-journal` 그룹(GID 190)만 추가로 받는다.

빌드 컨텍스트는 저장소 루트다. 아래 명령은 모두 저장소 루트에서 실행한다.

## 1. 사전 준비

### 1.1 journal 영속화

`/etc/systemd/journald.conf.d/persistent.conf`:

```ini
[Journal]
Storage=persistent
SystemMaxUse=1G
MaxRetentionSec=90day
```

```sh
sudo mkdir -p /var/log/journal
sudo systemctl restart systemd-journald
getent group systemd-journal   # GID가 190인지 확인
```

GID가 190이 아니면 `deploy/quadlet/elwatch.container`의 `GroupAdd=` 값을 바꾼다.

### 1.2 dnf-automatic (notify-only)

`/etc/dnf/automatic.conf`:

```ini
[commands]
upgrade_type = security

[emitters]
emit_via = stdio
```

`/etc/systemd/system/dnf-automatic-notifyonly.service.d/locale.conf`:

```ini
[Service]
Environment=LC_ALL=C.UTF-8
UnsetEnvironment=LANGUAGE
```

에이전트는 dnf-automatic의 영어 출력만 해석하므로 호스트 언어와 관계없이 출력을 영어로 고정한다. `LANGUAGE`가 설정되어 있으면 `LC_ALL`보다 우선하므로 함께 제거한다. 이 설정이 없으면 번역된 출력(예: `LANG=ko_KR.UTF-8`)이 패키지 목록 대신 원문 그대로 "형식 확인 필요" 알림으로 오고, 업데이트가 없는 날에도 올 수 있다.

```sh
sudo dnf install -y dnf-automatic
sudo systemctl daemon-reload
sudo systemctl enable --now dnf-automatic-notifyonly.timer
```

## 2. 이미지 준비

릴리스 이미지는 `v*.*.*` 태그를 push하면 GitHub Actions(`release` 워크플로)가 테스트 후 빌드해 `ghcr.io/jhyeok1023/elwatch:<버전>`으로 올리고, 빌드 출처 증명(provenance attestation)을 함께 게시한다. 워크플로 실행 요약에 digest가 고정된 `Image=` 줄이 나온다.

`deploy/quadlet/elwatch.container`의 `Image=` 줄을 그 값으로 바꾼다. 태그 대신 digest로 고정하므로 레지스트리의 태그가 바뀌어도 서버의 이미지는 바뀌지 않는다. 같은 설정 형식 안의 업그레이드는 새 릴리스의 digest로 바꾸고 `daemon-reload` 후 재시작한다. 0.1.x에서 올릴 때는 이것만으로 되지 않으므로 [0.1.x에서 업그레이드](#01x에서-업그레이드)를 따른다.

받기 전에 출처를 확인하려면(선택, `gh` CLI 필요):

```sh
gh attestation verify oci://ghcr.io/jhyeok1023/elwatch@sha256:<digest> --owner jhyeok1023
```

직접 빌드할 때는 root 이미지 저장소에 빌드하고 `Image=localhost/elwatch:latest`, `Pull=never`로 바꾼다.

```sh
sudo podman build -f deploy/Containerfile -t localhost/elwatch:latest .
```

- 빌드 스테이지: `ubi10/ubi:10.3` + Go 1.27.5 (공식 tarball, sha256 고정 검증). cgo가 필요해 gcc, glibc-devel, systemd-devel(`sd-journal.h`)을 설치한다.
- 라이선스 스테이지: `go-licenses`로 바이너리에 링크되는 의존성의 LICENSE와 NOTICE를 모아 런타임 이미지의 `/licenses/third_party`에 넣는다. `go-licenses`가 다루지 않는 Go 표준 라이브러리의 LICENSE는 따로 복사한다. 허용되지 않거나 식별되지 않는 라이선스가 있으면 빌드가 실패한다.
- 런타임 스테이지: `ubi10/ubi-minimal:10.3` + `systemd-libs`(sdjournal이 `libsystemd.so.0`을 로드), `ca-certificates`.
- 두 베이스 이미지의 태그는 같은 마이너(10.3)로 맞춘다. 올릴 때는 함께 올린다.

## 3. Discord 웹훅 secret 생성

URL이 셸 히스토리에 남지 않도록 프롬프트로 입력받아 stdin으로 넘긴다.

```sh
sudo bash -c 'read -rsp "Discord webhook URL: " url; echo; printf "%s" "$url" | podman secret create elwatch-discord-webhook -; unset url'
```

교체할 때는 `podman secret create --replace`를 쓴다. secret 값은 저장소나 quadlet 파일에 넣지 않는다. 에이전트는 이 secret을 `/run/elwatch/secrets/discord-webhook`에서 읽는다. secret 이름을 바꾸면 quadlet `Secret=` 줄의 첫 값만 바꾸고 target은 그대로 둔다 (docs/configuration.md 참고).

## 4. Healthchecks.io 체크와 heartbeat secret 생성

에이전트는 시작하고 1분이 지난 뒤부터 1분마다 Healthchecks.io에 ping을 보내고(ADR 0010), 알림 전송이 1분 넘게 막히거나 알림 3건을 연속으로 버리면 `/fail`을 보낸다(ADR 0024). ELWatch의 Discord 웹훅이 막혀도 알려야 하므로 알림 채널은 웹훅이 아닌 것(예: 이메일)으로 정한다.

1. Healthchecks.io에서 체크를 만든다. Period는 1분, Grace는 5분으로 둔다.
2. 체크 설정에서 "Only POST"를 켠다.
3. 알림 채널(이메일 등)을 체크에 연결한다. ELWatch의 Discord 웹훅은 쓰지 않는다.
4. 체크의 ping URL로 secret을 만든다. 3장과 같은 방법으로 입력받는다.

```sh
sudo bash -c 'read -rsp "Healthchecks.io ping URL: " url; echo; printf "%s" "$url" | podman secret create elwatch-heartbeat-url -; unset url'
```

ping URL은 인증 없이 쓸 수 있는 비밀 값이다. 저장소나 quadlet 파일에 넣지 않고, 교체할 때는 `podman secret create --replace`를 쓴다. 설정에 `Heartbeat` 문서가 있는데 이 secret이 없거나 비어 있으면 에이전트는 시작하지 않는다. heartbeat를 쓰지 않으려면 `Heartbeat` 문서와 quadlet의 해당 `Secret=` 줄을 지운다.

- 정상 종료할 때는 신호를 보내지 않는다. 재시작은 grace 안에 끝나므로 알림이 오지 않는다.
- 계획된 점검 전에는 대시보드에서 체크를 pause한다. 점검 뒤 에이전트의 다음 ping이 체크를 up으로 되돌린다.
- 알림 전송이 첫 실패 후 1분 넘게 막히면 막힌 동안 1분마다 `/fail`을 보낸다. 전송이 복구되면 약 1분 안에 나가는 다음 정기 ping으로 체크가 up으로 돌아온다.
- Discord가 메시지 자체를 거부해(4xx) 알림 3건을 연속으로 버려도 `/fail`을 1분마다 보낸다 (ADR 0024). 마지막으로 버린 뒤 1시간이 지나거나 알림 전송이 한 번 성공하면 다음 정기 ping으로 체크가 up으로 돌아온다. 1시간 안에 알림을 또 버리면 마지막으로 버린 때부터 1시간을 다시 잰다.

heartbeat는 에이전트의 메인 루프가 돌고 있다는 것만 알린다. journal을 계속 읽고 있다는 뜻은 아니다. 에러 없이 읽기가 멈추면(예: 새로 회전된 journal 파일을 컨테이너가 읽지 못할 때) ping은 계속 나간다. 에이전트 로그에는 처리한 엔트리가 남지 않으므로, 상태 볼륨의 커서 이후 호스트 journal에 엔트리가 쌓여 있는지로 확인한다.

```sh
dir=$(sudo podman volume inspect --format '{{.Mountpoint}}' systemd-elwatch-state)
sudo journalctl --after-cursor="$(sudo cat "$dir/cursor")" _SYSTEMD_UNIT=sshd.service
sudo ausearch -m AVC,USER_AVC -ts recent
```

SSH 로그인 알림을 켠 경우, `journalctl`이 몇 분 지난 sshd 엔트리를 보여 주면 에이전트가 그 엔트리를 아직 처리하지 않은 것이다. 알림을 보내지 않은 엔트리의 커서는 5초 주기로 저장하고, dnf-automatic이나 restic 실행이 버퍼에 있는 동안은 저장하지 않는다. 그래서 커서가 dnf-automatic 실행 중에는 수 분, restic 실행 중에는 최대 `maxRunTime`의 두 배(기본 96시간)까지 뒤처질 수 있으니, 그런 실행이 진행 중이면 오래된 엔트리를 이상으로 보지 않는다. 읽기 거부는 `ausearch`의 AVC로 확인한다 (8.3 참고).

## 5. 설정 파일 설치와 quadlet 설치

### 5.1 설정 파일

설정은 `/etc/elwatch/elwatch.yaml` 파일 하나다. 형식과 필드는 [docs/configuration.md](configuration.md)에 있다. 기준 설정 `deploy/config/elwatch.yaml`은 restic 알림을 뺀 모든 기능을 기본값으로 켠다. 쓰지 않는 기능(예: heartbeat)의 문서는 지우고, restic을 쓰는 호스트에서는 파일 끝의 restic 알림 주석을 푼다. 설정이 없으면 에이전트는 시작하지 않는다.

SELinux Enforcing을 전제로, 디렉터리를 `container_file_t`로 영구 라벨링한다 (ADR 0014). `:Z`, `chcon`, `setenforce 0`은 쓰지 않는다.

```sh
sudo mkdir -p /etc/elwatch
sudo chmod 0755 /etc/elwatch
sudo install -o root -g root -m 0644 deploy/config/elwatch.yaml /etc/elwatch/elwatch.yaml
sudo semanage fcontext -a -t container_file_t '/etc/elwatch(/.*)?'
sudo restorecon -Rv /etc/elwatch
ls -Zd /etc/elwatch
ls -Z /etc/elwatch
```

`/etc/elwatch`의 SELinux 라벨은 다른 컨테이너의 쓰기를 막지 않는 것으로 본다. 8.2의 `/etc/elwatch` 항목을 확인한다.

설정을 고친 뒤에는 검증하고 `sudo systemctl restart elwatch.service`로 재시작한다. 설정은 시작할 때만 읽는다. 검증은 최소 권한으로 실행한다.

```sh
sudo podman run --rm --network=none --cap-drop=all --read-only \
  --security-opt=no-new-privileges \
  -v /etc/elwatch:/etc/elwatch:ro \
  ghcr.io/jhyeok1023/elwatch@sha256:<digest> validate
```

`validate`는 설정 파일의 구문과 내용만 검사한다. 서비스 타입 `elwatch.process`가 설정 파일을 읽을 수 있는지는 확인하지 않는다.

### 5.2 quadlet 설치와 시작

먼저 8.1의 SELinux 정책을 적용한다. 정책 없이 시작하면 journal을 열지 못해 종료한다.

```sh
sudo install -m 0644 deploy/quadlet/elwatch.container deploy/quadlet/elwatch-state.volume /etc/containers/systemd/
sudo systemctl daemon-reload
sudo systemctl start elwatch.service
```

`[Install]`의 `WantedBy=multi-user.target`은 quadlet generator가 처리하므로 별도 `enable`이 필요 없다.

시작한 뒤 `/etc/elwatch` 읽기가 거부되지 않았는지 확인한다. 거부는 8.3의 방법으로 확인한다.

```sh
sudo ausearch -m AVC,USER_AVC -ts recent
```

문법 검증(선택):

```sh
sudo /usr/libexec/podman/quadlet -dryrun
```

## 6. 로그 확인

```sh
sudo systemctl status elwatch.service
sudo journalctl -u elwatch.service -f
```

네트워크나 Discord 장애 중이거나 웹훅이 폐기되면 알림은 버려지지 않고 대기하며, 로그에 `send notification failed, retrying` 경고가 반복된다 (ADR 0009 참고). 장애가 풀리면 밀린 알림을 순서대로 보낸다. 웹훅이 폐기된 경우(상태 코드 401, 403, 404)에는 3장의 방법으로 secret을 교체한 뒤 서비스를 재시작한다.

```sh
sudo systemctl restart elwatch.service
```

알림 전송이 1분 넘게 막히거나 알림 3건을 연속으로 버리면 에이전트가 Healthchecks.io에 `/fail`을 보내고, 체크에 연결한 채널로 알림이 온다 (ADR 0024 참고). 알림을 버렸을 때는 `give up sending notification` 오류가, 1시간이 지나 `/fail`을 멈출 때는 `dropped notifications expired`가 로그에 남는다. heartbeat 전송이 실패하면 `send heartbeat failed` 경고가 남는다. `heartbeat check not found` 에러가 함께 남으면 ping URL이 잘못되었거나 체크가 삭제된 것이다. 4장의 방법으로 secret을 교체한 뒤 서비스를 재시작한다. Healthchecks.io는 없는 체크나 무시한 ping에도 상태 코드 200을 돌려주므로, 에이전트는 응답 본문이 정확히 `OK`일 때만 성공으로 본다. 체크를 삭제하면 Healthchecks.io는 알림을 보내지 않으므로 이 로그로만 알 수 있다.

## 7. 설계 메모

### 상태 볼륨의 `:U,Z`

`elwatch-state.volume`은 podman이 관리하는 named volume(`systemd-elwatch-state`)이고 이 컨테이너만 쓴다.

- `U`: 볼륨을 컨테이너 사용자(10001)의 소유로 chown한다. 이미지에 passwd 항목이 없어도 쓰기가 가능하다.
- `Z`: 이 컨테이너 전용 private SELinux 레이블을 붙인다. 다른 컨테이너와 공유하지 않으므로 허용되는 범위다. 볼륨을 공유하게 되면 `z` 또는 레이블 정책을 다시 검토한다.

### 같은 업데이트 목록의 알림

패키지 목록이 지난 알림과 같으면 7일마다만 다시 알린다 (ADR 0008 참고). 건너뛴 실행은 로그에 `security updates unchanged, notification skipped`로 남는다. 마지막 알림 기록은 상태 볼륨의 `notice` 파일에 있다.

### 유닛 실패 알림

systemd 유닛이 실패하면 PID 1이 남기는 journal 엔트리(`MESSAGE_ID=d9b373ed...`, "Failed with result")로 감지한다 (ADR 0011). `init.scope`는 이미 읽고 있으므로 권한, 마운트, SELinux 규칙을 추가하지 않는다. 출처가 PID 1이 아닌 엔트리는 알리지 않는다.

`possible spoofed ...` 경고 로그를 위조 탐지 신호로 쓰지 않는다. 에이전트는 켜진 기능이 쓰는 유닛과 `init.scope`의 엔트리만 읽으므로, 이 경고는 그 유닛 안의 프로세스가 남긴 엔트리의 출처가 예상과 다를 때만 남는다. 일반 유저가 자기 세션에서 `logger`나 `sd_journal_send`로 넣은 엔트리는 읽지 않으므로 알림도 경고도 없다.

알리지 않을 유닛은 설정의 `UnitFailureAlert` 문서에 이름 그대로(완전 일치, 템플릿 인스턴스는 각각) 적는다. 인스턴스 없는 템플릿 이름(`getty@.service`)은 어떤 실패와도 일치하지 않으므로 설정 에러가 된다. 이 문서가 없으면 유닛 실패 알림 자체가 꺼진다.

```yaml
apiVersion: elwatch/v1alpha1
kind: UnitFailureAlert
spec:
  ignore:
    - packagekit.service
    - getty@tty1.service
```

같은 유닛의 실패는 마지막으로 알린 실패로부터 10분 안이면 알리지 않고 `unit failure suppressed`로 로그에만 남긴다 (ADR 0016). 이 기록은 메모리에만 있고, 10분이 지난 기록은 다음 실패를 기록할 때 지운다.

이름이 서로 다른 유닛(예: 템플릿 인스턴스)의 실패가 한꺼번에 몰리면 각각 알리고, 알림은 하나씩 보내므로 Discord rate limit에 걸리면 SSH 로그인 같은 다른 알림이 늦어진다. 전송이 1분 넘게 막히면 heartbeat `/fail`로 알 수 있다. 형식 확인이 필요한 유닛 실패 알림(`유닛 실패 알림: 형식 확인 필요`)은 10분 억제 없이 매번 보낸다.

### journal은 재레이블하지 않는다

`/var/log/journal`은 `:ro`만 쓰고 `:z`/`:Z`를 붙이지 않는다. 재레이블하면 journald 자체가 깨질 수 있다.

### Secret 옵션

`type=mount,uid=10001,gid=10001,mode=0400,target=...`을 쓴다. target은 에이전트가 읽는 고정 경로(`/run/elwatch/secrets/discord-webhook`, `/run/elwatch/secrets/heartbeat-url`)이며 바꾸지 않는다. `quadlet -dryrun`이 `type=mount,uid=10001,gid=10001,mode=0400,target=...` 형식을 그대로 `podman run --secret`에 전달함을 확인했다.

## 8. SELinux 정책

SELinux는 Enforcing을 전제로 한다. 에이전트는 SELinux 설정을 스스로 바꾸지 않는다. `setenforce 0`, permissive/disabled 전환, `chcon`, journal 재레이블, `label=disable`은 해결책이 아니다.

기본 컨테이너 타입(`container_t`)은 호스트 journal(`var_log_t`)을 읽지 못하고, 이 거부는 dontaudit 규칙 때문에 AVC로 남지 않는다. 그래서 이 컨테이너 전용 타입 `elwatch.process`를 정의한 정책 `deploy/selinux/elwatch.cil`을 쓴다. Rocky Linux 10.3에서 udica 0.2.8로 생성해 검토했고, 호스트에서 확인한 AVC 거부에 맞춰 수정했다. 변경 내용은 파일 머리 주석에 있다.

### 8.1 적용

quadlet을 시작하기 전에 한 번 적용한다. udica의 기본 템플릿이 필요하다.

```sh
sudo dnf install -y udica
sudo semodule -i deploy/selinux/elwatch.cil /usr/share/udica/templates/base_container.cil
sudo semodule -l | grep -E '^(elwatch|base_container)$'
```

`deploy/quadlet/elwatch.container`에는 `SecurityLabelType=elwatch.process`가 이미 들어 있다.

### 8.2 허용 범위

- `var_log_t`: 디렉터리와 파일 읽기, 파일 mmap(libsystemd), 디렉터리 inotify 감시. 쓰기·생성·삭제는 없다. 마운트가 `/var/log/journal`뿐이라 다른 로그에는 닿지 않는다.
- `container_file_t`: 상태 볼륨과 secret 읽기·쓰기. 기본 템플릿의 `mcs_constrained_type` 때문에 이 컨테이너의 MCS 카테고리가 붙은 파일로 제한된다. 카테고리가 없는 파일은 아래 `/etc/elwatch` 항목을 참고한다.
- `/etc/elwatch`: 호스트 디렉터리를 `:ro`로 마운트한다. 파일은 `container_file_t`로 라벨링하며 elwatch는 읽기만 한다. `elwatch.cil`은 바꾸지 않았다.
  - 라벨이 `container_file_t`, 레벨 `s0`이므로 SELinux 수준에서는 다른 `container_t` 컨테이너도 이 파일을 읽고 쓸 수 있는 것으로 본다. 그런 컨테이너의 쓰기를 막는 것은 DAC(`root:root`, `0644`)와 그 컨테이너가 `/etc/elwatch`를 마운트하는지 여부뿐이다. 설정 파일이 바뀌거나 지워지면 알림이 꺼질 수 있다.
  - 이 판단과, `elwatch.process`가 MCS 카테고리가 없는(`s0`) 파일을 읽을 수 있는지는 호스트에서 확인하지 않았다. 다음 명령으로 확인한다. 결과가 다르면 정책이나 라벨을 바꾸기 전에 기록하고 검토한다.

    ```sh
    sudo sesearch -A -s container_t -t container_file_t -c file -p write
    sudo sesearch -A -s elwatch.process -t container_file_t -c file -p read
    sudo ausearch -m AVC,USER_AVC -ts recent
    ```
- `http_port_t` `name_connect`: Discord 웹훅과 Healthchecks.io heartbeat(`hc-ping.com:443`)의 HTTPS 연결. `http_port_t`에 묶인 다른 포트(80, 8443 등)도 SELinux상 허용되지만 프로그램은 https 웹훅 URL과 https ping URL만 받는다. listen/bind는 허용하지 않는다.

### 8.3 거부가 생길 때

```sh
sudo ausearch -m AVC,USER_AVC -ts recent
sudo journalctl -u elwatch.service -n 50
```

거부된 권한과 대상 타입을 확인한 뒤, 필요한 최소 규칙만 정책에 추가하고 검토 후 다시 적용한다. `audit2allow` 출력은 검토 전에 적용하지 않는다.

### 8.4 되돌리기

```sh
sudo semodule -r elwatch
```

`base_container`는 다른 udica 정책도 쓰는 공용 템플릿이므로, 다른 udica 정책이 없을 때만 함께 제거한다.

## 0.1.x에서 업그레이드

0.2.0부터 환경변수 대신 `/etc/elwatch/elwatch.yaml`을 읽고, quadlet의 secret target이 바뀌었다. `Image=`의 digest만 바꾸면 에이전트가 설정 파일이 없어 시작하지 않는다. 아래 순서를 따른다.

1. 설정 파일을 만든다. `deploy/config/elwatch.yaml`을 설치하고 `/etc/elwatch`에 SELinux 라벨을 영구 적용한다 (5.1, ADR 0014). `:Z`, `chcon`, `setenforce 0`은 쓰지 않는다. 0.1.x에서 환경변수로 바꾼 값(`ELWATCH_SSH_UNITS` 등)이 있으면 설정 파일에 옮긴다 (configuration.md의 "환경변수에서 옮기기").

   ```sh
   sudo mkdir -p /etc/elwatch
   sudo chmod 0755 /etc/elwatch
   sudo install -o root -g root -m 0644 deploy/config/elwatch.yaml /etc/elwatch/elwatch.yaml
   sudo semanage fcontext -a -t container_file_t '/etc/elwatch(/.*)?'
   sudo restorecon -Rv /etc/elwatch
   ls -Zd /etc/elwatch
   ```

2. 새 이미지로 설정을 검증한다 (5.1의 `validate` 명령, `<digest>`는 새 릴리스 값).
3. quadlet을 다시 설치한다. discord secret의 target이 `/run/elwatch/discord-webhook`에서 `/run/elwatch/secrets/discord-webhook`으로 바뀌었고, `Environment=` 줄은 없어졌다. SELinux 정책(8.1)이 바뀌었으면 함께 다시 적용한다.

   ```sh
   sudo install -m 0644 deploy/quadlet/elwatch.container deploy/quadlet/elwatch-state.volume /etc/containers/systemd/
   ```

4. heartbeat를 정한다. 쓰려면 4장의 방법으로 podman secret `elwatch-heartbeat-url`을 만든다. 쓰지 않으려면 설정 파일의 `Heartbeat` 문서와 quadlet의 `elwatch-heartbeat-url` `Secret=` 줄을 지운다. 둘 중 하나를 하지 않으면 에이전트가 시작하지 않는다.
5. `Image=`를 새 digest로 바꾸고 `daemon-reload` 후 재시작한다.

   ```sh
   sudo systemctl daemon-reload
   sudo systemctl restart elwatch.service
   ```

시작한 뒤 `sudo ausearch -m AVC,USER_AVC -ts recent`로 거부가 없는지 확인한다.
