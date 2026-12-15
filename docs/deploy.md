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

```sh
sudo dnf install -y dnf-automatic
sudo systemctl enable --now dnf-automatic-notifyonly.timer
```

## 2. 이미지 준비

릴리스 이미지는 `v*.*.*` 태그를 push하면 GitHub Actions(`release` 워크플로)가 테스트 후 빌드해 `ghcr.io/jhyeok1023/elwatch:<버전>`으로 올리고, 빌드 출처 증명(provenance attestation)을 함께 게시한다. 워크플로 실행 요약에 digest가 고정된 `Image=` 줄이 나온다.

`deploy/quadlet/elwatch.container`의 `Image=` 줄을 그 값으로 바꾼다. 태그 대신 digest로 고정하므로 레지스트리의 태그가 바뀌어도 서버의 이미지는 바뀌지 않는다. 업그레이드할 때는 새 릴리스의 digest로 바꾸고 `daemon-reload` 후 재시작한다.

받기 전에 출처를 확인하려면(선택, `gh` CLI 필요):

```sh
gh attestation verify oci://ghcr.io/jhyeok1023/elwatch@sha256:<digest> --owner jhyeok1023
```

직접 빌드할 때는 root 이미지 저장소에 빌드하고 `Image=localhost/elwatch:latest`, `Pull=never`로 바꾼다.

```sh
sudo podman build -f deploy/Containerfile -t localhost/elwatch:latest .
```

- 빌드 스테이지: `ubi10/ubi:10.3` + Go 1.27.5 (공식 tarball, sha256 고정 검증). cgo가 필요해 gcc, glibc-devel, systemd-devel(`sd-journal.h`)을 설치한다.
- 런타임 스테이지: `ubi10/ubi-minimal:10.3` + `systemd-libs`(sdjournal이 `libsystemd.so.0`을 로드), `ca-certificates`.
- 두 베이스 이미지의 태그는 같은 마이너(10.3)로 맞춘다. 올릴 때는 함께 올린다.

## 3. Discord 웹훅 secret 생성

URL이 셸 히스토리에 남지 않도록 프롬프트로 입력받아 stdin으로 넘긴다.

```sh
sudo bash -c 'read -rsp "Discord webhook URL: " url; echo; printf "%s" "$url" | podman secret create elwatch-discord-webhook -; unset url'
```

교체할 때는 `podman secret create --replace`를 쓴다. secret 값은 저장소나 quadlet 파일에 넣지 않는다.

## 4. quadlet 설치와 시작

```sh
sudo install -m 0644 deploy/quadlet/elwatch.container deploy/quadlet/elwatch-state.volume /etc/containers/systemd/
sudo systemctl daemon-reload
sudo systemctl start elwatch.service
```

`[Install]`의 `WantedBy=multi-user.target`은 quadlet generator가 처리하므로 별도 `enable`이 필요 없다.

문법 검증(선택):

```sh
sudo /usr/libexec/podman/quadlet -dryrun
```

## 5. 로그 확인

```sh
sudo systemctl status elwatch.service
sudo journalctl -u elwatch.service -f
```

## 6. 설계 메모

### 상태 볼륨의 `:U,Z`

`elwatch-state.volume`은 podman이 관리하는 named volume(`systemd-elwatch-state`)이고 이 컨테이너만 쓴다.

- `U`: 볼륨을 컨테이너 사용자(10001)의 소유로 chown한다. 이미지에 passwd 항목이 없어도 쓰기가 가능하다.
- `Z`: 이 컨테이너 전용 private SELinux 레이블을 붙인다. 다른 컨테이너와 공유하지 않으므로 허용되는 범위다. 볼륨을 공유하게 되면 `z` 또는 레이블 정책을 다시 검토한다.

### journal은 재레이블하지 않는다

`/var/log/journal`은 `:ro`만 쓰고 `:z`/`:Z`를 붙이지 않는다. 재레이블하면 journald 자체가 깨질 수 있다.

### Secret 옵션

`type=mount,uid=10001,gid=10001,mode=0400,target=...`을 쓴다. `quadlet -dryrun`이 이 값을 그대로 `podman run --secret`에 전달함을 확인했다.

## 7. SELinux 문제 해결

SELinux는 Enforcing을 전제로 한다. 에이전트는 SELinux 설정을 스스로 바꾸지 않는다. `setenforce 0`, permissive/disabled 전환, `chcon`, journal 재레이블은 해결책이 아니다.

### 7.1 거부 확인

```sh
sudo ausearch -m AVC,USER_AVC -ts recent
```

journal 읽기에서 `container_t`가 `var_log_t` 파일을 읽지 못해 거부될 가능성이 있다. 실제 거부가 나타났을 때만 아래 절차로 간다.

### 7.2 udica로 정책 생성

```sh
sudo dnf install -y udica
sudo podman inspect elwatch | sudo udica elwatch_container
```

1. 생성된 `elwatch_container.cil`의 내용을 검토한다. 필요한 접근(journal 읽기, 상태 디렉터리)만 허용하는지 확인한다.
2. 검토 후에만 적용한다. 적용 명령은 udica 출력이 안내하는 `semodule -i ...`를 따른다.
3. quadlet에 `SecurityLabelType=<타입>`을 추가하고 `daemon-reload` 후 재시작한다.

`<타입>` 이름은 호스트에서 udica가 출력한 값을 그대로 쓴다. 이 문서의 어떤 값도 추측해 적지 않는다.

### 7.3 재확인

```sh
sudo ausearch -m AVC,USER_AVC -ts recent
sudo journalctl -u elwatch.service -n 50
```
