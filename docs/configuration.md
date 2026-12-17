# 설정

ELWatch는 YAML 설정 파일로 동작을 정합니다. 환경변수(`ELWATCH_*`)는 더 이상 읽지 않습니다.

## 개요

설정은 kubectl 매니페스트와 같은 모양입니다.

- 모든 문서는 `apiVersion: elwatch/v1alpha1`, `kind`, `spec`으로 구성됩니다. 기능 하나가 `kind` 하나입니다.
- 한 파일에 `---`로 여러 문서를 적을 수 있고, `-f`로 파일 하나 또는 디렉터리를 넘깁니다 (`kubectl apply -f`와 같습니다).
- `elwatch validate`는 실행 없이 설정만 검증합니다 (`kubectl apply --dry-run`에 해당합니다).
- 비밀 값은 YAML에 적지 않고 podman secret의 이름만 적습니다 (`secretKeyRef`와 같습니다). quadlet의 `Secret=` 줄이 secret을 컨테이너에 마운트하고(kubelet의 역할), 에이전트는 마운트된 파일을 읽습니다. 에이전트는 podman 소켓에 접근하지 않습니다.

## 파일 위치와 -f 규칙

기본 경로는 `/etc/elwatch`(디렉터리)입니다. `-f PATH`로 바꿀 수 있고 `PATH`는 파일 또는 디렉터리입니다.

- 디렉터리를 주면 바로 아래의 `*.yaml`, `*.yml` 파일만 이름순으로 읽습니다. 숨김 파일과 하위 디렉터리는 무시합니다. 읽을 파일이 없으면 에러입니다.
- 파일 하나는 64 KiB까지입니다.
- `---`만 있는 빈 문서는 건너뜁니다.

## 전체 예시

`deploy/config/elwatch.yaml`과 같은 내용이며, 모든 kind를 기본값으로 적은 것입니다.

```yaml
apiVersion: elwatch/v1alpha1
kind: Agent
spec:
  logLevel: info
  journalDir: /var/log/journal
  stateDir: /var/lib/elwatch
---
apiVersion: elwatch/v1alpha1
kind: DiscordNotifier
spec:
  webhookURLSecret: elwatch-discord-webhook
---
apiVersion: elwatch/v1alpha1
kind: Heartbeat
spec:
  pingURLSecret: elwatch-heartbeat-url
---
apiVersion: elwatch/v1alpha1
kind: SSHLoginAlert
spec:
  units:
    - sshd.service
  comms:
    - sshd-session
  exes:
    - /usr/libexec/openssh/sshd-session
---
apiVersion: elwatch/v1alpha1
kind: SecurityUpdateAlert
spec:
  units:
    - dnf-automatic-notifyonly.service
  comms:
    - dnf-automatic
---
apiVersion: elwatch/v1alpha1
kind: UnitFailureAlert
spec:
  ignore: []
```

필요한 것만 남긴 최소 예시입니다. `spec`을 생략하거나 `{}`로 두면 기본값으로 켭니다.

```yaml
apiVersion: elwatch/v1alpha1
kind: DiscordNotifier
---
apiVersion: elwatch/v1alpha1
kind: SSHLoginAlert
spec: {}
---
apiVersion: elwatch/v1alpha1
kind: UnitFailureAlert
spec:
  ignore:
    - packagekit.service
    - getty@tty1.service
```

## kind별 필드

`spec`에서 생략한 필드는 기본값을 씁니다. 리스트를 적으면 기본값을 대체합니다(추가가 아닙니다).

### Agent

| 필드 | 기본값 | 설명 |
|---|---|---|
| `logLevel` | `info` | 로그 수준. `debug`, `info`, `warn`, `error` 중 하나입니다. |
| `journalDir` | `/var/log/journal` | 읽을 journal 디렉터리(절대 경로)입니다. |
| `stateDir` | `/var/lib/elwatch` | 상태 파일 디렉터리(절대 경로)입니다. |

### DiscordNotifier

| 필드 | 기본값 | 설명 |
|---|---|---|
| `webhookURLSecret` | `elwatch-discord-webhook` | 웹훅 URL을 담은 podman secret의 이름입니다. |

### Heartbeat

| 필드 | 기본값 | 설명 |
|---|---|---|
| `pingURLSecret` | `elwatch-heartbeat-url` | Healthchecks.io ping URL을 담은 podman secret의 이름입니다. |

### SSHLoginAlert

| 필드 | 기본값 | 설명 |
|---|---|---|
| `units` | `[sshd.service]` | SSH 로그인 로그로 인정할 systemd 유닛입니다. |
| `comms` | `[sshd-session]` | 인정할 프로세스 이름(`_COMM`)입니다. |
| `exes` | `[/usr/libexec/openssh/sshd-session]` | 인정할 실행 파일 경로(`_EXE`, 절대 경로)입니다. |

### SecurityUpdateAlert

| 필드 | 기본값 | 설명 |
|---|---|---|
| `units` | `[dnf-automatic-notifyonly.service]` | dnf-automatic 출력으로 인정할 systemd 유닛입니다. |
| `comms` | `[dnf-automatic]` | 인정할 프로세스 이름(`_COMM`)입니다. |

### UnitFailureAlert

| 필드 | 기본값 | 설명 |
|---|---|---|
| `ignore` | `[]` | 알리지 않을 유닛 이름입니다. 완전 일치이며 템플릿 인스턴스는 각각 적습니다. |

## 기능 켜고 끄기

- `DiscordNotifier`는 필수입니다. 없으면 에러입니다.
- `Agent`는 기능이 아니므로 문서가 없으면 기본값을 씁니다.
- `Heartbeat`, `SSHLoginAlert`, `SecurityUpdateAlert`, `UnitFailureAlert`는 문서가 있어야 켜집니다. 문서를 지우면 꺼집니다. 기능을 끄려고 `units`, `comms`, `exes`를 빈 리스트로 적으면 에러이므로 문서를 지워 주십시오.
- 알림 kind(`SSHLoginAlert`, `SecurityUpdateAlert`, `UnitFailureAlert`)가 하나도 없으면 감시할 것이 없으므로 에러입니다.
- `Heartbeat` 문서를 지우면 quadlet의 heartbeat `Secret=` 줄도 지울 수 있습니다.

## secret 참조

YAML에는 podman secret의 이름만 적습니다. 에이전트는 `/run/elwatch/secrets/<이름>` 파일을 읽습니다. 이 파일은 quadlet의 `Secret=` 줄이 만듭니다.

```ini
Secret=elwatch-discord-webhook,type=mount,uid=10001,gid=10001,mode=0400,target=/run/elwatch/secrets/elwatch-discord-webhook
```

`target`의 마지막 경로 요소는 YAML의 secret 이름과 같아야 합니다. 기본 이름을 바꾸면 YAML, `Secret=` 줄, `podman secret create` 이름을 함께 바꿔 주십시오. secret 이름 자리에 URL을 잘못 붙여 넣어도 값이 새지 않도록, 에러 메시지에는 이름 대신 허용되지 않는 문자의 위치만 나옵니다. secret 값은 에러와 로그에 나오지 않습니다.

## 검증 규칙

- `apiVersion`은 `elwatch/v1alpha1`이어야 합니다. 모르는 `kind`, 모르는 키, 중복 키는 에러입니다.
- 같은 `kind`가 두 번 나오면 에러입니다. 다른 파일에 나와도 마찬가지입니다.
- `units`, `comms`, `exes`는 빈 리스트일 수 없고, 항목은 비어 있지 않아야 하며 제어 문자를 포함할 수 없습니다.
- 경로(`journalDir`, `stateDir`, `exes` 항목)는 절대 경로이고 제어 문자를 포함할 수 없습니다.
- `ignore` 항목은 올바른 systemd 유닛 이름이어야 합니다.
- secret 이름은 `^[A-Za-z0-9][A-Za-z0-9._-]*$`이고 253자 이하입니다.
- YAML 구문 에러에는 줄 번호가 포함됩니다.

## 명령

```text
elwatch [run] [-f PATH]          에이전트 실행 (기본 -f /etc/elwatch)
elwatch validate [-f PATH]       설정 검증
elwatch config default           모든 kind를 기본값으로 출력
```

알 수 없는 명령은 사용법을 출력하고 종료 코드 2로 끝납니다.

### validate

설정을 읽고 검증만 합니다. secret 파일은 열지 않으므로 secret이 없어도 실행할 수 있습니다. 성공하면 켜지는 기능을 나열하고 `configuration is valid`를 출력합니다. 실패하면 에러를 출력하고 종료 코드 1로 끝납니다.

```sh
elwatch validate -f deploy/config/elwatch.yaml
```

컨테이너 이미지로 실행할 때는 설정 디렉터리를 읽기 전용으로 마운트합니다. `/etc/elwatch`는 `container_file_t`로 라벨링되어 있으므로 기본 `container_t` 타입으로도 읽을 수 있을 것으로 예상하지만, 호스트에서 확인하지는 않았습니다. 거부되면 `sudo ausearch -m AVC,USER_AVC -ts recent`로 확인해 주십시오.

```sh
sudo podman run --rm -v /etc/elwatch:/etc/elwatch:ro ghcr.io/jhyeok1023/elwatch@sha256:<digest> validate
```

### config default

모든 kind를 기본값으로 담은 YAML을 출력합니다. 출력은 그대로 `validate`를 통과하고 모든 기능이 켜집니다.

```sh
sudo podman run --rm ghcr.io/jhyeok1023/elwatch@sha256:<digest> config default
```

## 호스트 설치 절차

SELinux는 Enforcing을 전제로 합니다. `setenforce 0`, `chcon`, 볼륨의 `:Z`는 쓰지 않습니다.

```sh
sudo mkdir -p /etc/elwatch
sudo chmod 0755 /etc/elwatch
sudo install -o root -g root -m 0644 deploy/config/elwatch.yaml /etc/elwatch/elwatch.yaml
sudo semanage fcontext -a -t container_file_t '/etc/elwatch(/.*)?'
sudo restorecon -Rv /etc/elwatch
ls -Zd /etc/elwatch
ls -Z /etc/elwatch
```

`ls -Z` 결과의 타입이 `container_file_t`인지 확인합니다. 파일에는 비밀 값이 없으므로 `0644`입니다.

`:Z` 대신 `semanage fcontext`를 쓰는 이유는 레이블이 `file_contexts` 규칙으로 저장되어 `restorecon`과 전체 재레이블(autorelabel) 뒤에도 유지되기 때문입니다. `:Z`는 파일의 xattr만 바꾸므로 `restorecon`이 되돌립니다 (ADR 0014 참고).

`elwatch.cil`은 바꾸지 않습니다. 이 정책이 `container_file_t` 읽기를 이미 허용하고, MCS 카테고리가 없는 파일(`s0`)도 읽을 수 있을 것으로 봅니다. 이는 호스트에서 확인한 값이 아니므로 서비스를 시작한 뒤 AVC 거부가 없는지 확인해 주십시오.

```sh
sudo ausearch -m AVC,USER_AVC -ts recent
```

되돌릴 때는 규칙을 지우고 레이블을 복원합니다.

```sh
sudo semanage fcontext -d '/etc/elwatch(/.*)?'
sudo restorecon -Rv /etc/elwatch
```

## 설정 변경 반영

설정은 에이전트가 시작할 때 한 번만 읽습니다. 파일을 고친 뒤 검증하고 재시작해 주십시오.

```sh
sudo podman run --rm -v /etc/elwatch:/etc/elwatch:ro ghcr.io/jhyeok1023/elwatch@sha256:<digest> validate
sudo systemctl restart elwatch.service
```

## 환경변수에서 옮기기

`ELWATCH_*` 환경변수는 더 이상 읽지 않으므로 quadlet의 `Environment=` 줄은 지워 주십시오. 동작이 하나 바뀝니다. 이전에는 모든 기능이 항상 켜졌지만 이제는 문서가 있는 기능만 켜집니다.

| 환경변수 | kind / 필드 |
|---|---|
| `ELWATCH_JOURNAL_DIR` | `Agent.spec.journalDir` |
| `ELWATCH_STATE_DIR` | `Agent.spec.stateDir` |
| `ELWATCH_LOG_LEVEL` | `Agent.spec.logLevel` |
| `ELWATCH_DISCORD_WEBHOOK_FILE` | `DiscordNotifier.spec.webhookURLSecret` (파일 경로가 아니라 secret 이름입니다) |
| `ELWATCH_HEARTBEAT_URL_FILE` | `Heartbeat.spec.pingURLSecret` (파일 경로가 아니라 secret 이름입니다) |
| `ELWATCH_SSH_UNITS` | `SSHLoginAlert.spec.units` |
| `ELWATCH_SSH_COMMS` | `SSHLoginAlert.spec.comms` |
| `ELWATCH_SSH_EXES` | `SSHLoginAlert.spec.exes` |
| `ELWATCH_SECUPDATE_UNITS` | `SecurityUpdateAlert.spec.units` |
| `ELWATCH_SECUPDATE_COMMS` | `SecurityUpdateAlert.spec.comms` |
| `ELWATCH_UNITFAIL_IGNORE` | `UnitFailureAlert.spec.ignore` |
