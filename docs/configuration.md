# 설정

ELWatch는 YAML 설정 파일로 동작을 정합니다. 환경변수(`ELWATCH_*`)는 더 이상 읽지 않습니다.

## 개요

설정은 kubectl 매니페스트와 같은 모양입니다.

- 모든 문서는 `apiVersion: elwatch/v1alpha1`, `kind`, `spec`으로 구성됩니다. 기능 하나가 `kind` 하나입니다.
- 설정은 YAML 파일 하나이고, 그 안에 `---`로 여러 문서를 적습니다. `-f`로 그 파일을 넘깁니다.
- `elwatch validate`는 실행 없이 설정만 검증합니다 (`kubectl apply --dry-run`에 해당합니다).
- 비밀 값은 YAML에 적지 않습니다. quadlet의 `Secret=` 줄이 podman secret을 고정 경로에 마운트하고, 에이전트는 그 파일을 읽습니다 (아래 "secret 파일" 참고). 에이전트는 podman 소켓에 접근하지 않습니다.

## 파일 위치와 -f 규칙

기본 경로는 `/etc/elwatch/elwatch.yaml`입니다. `-f FILE`로 바꿀 수 있습니다.

- `FILE`은 파일 하나입니다. 디렉터리를 주면 에러입니다.
- 파일은 64 KiB까지입니다.
- 빈 문서(`---`만 있거나 주석만 있는 문서)와 null 문서(`--- ~`, `null`)는 건너뜁니다.

## 전체 예시

모든 kind를 기본값으로 적은 것입니다. `deploy/config/elwatch.yaml`과 같은 내용이지만, 기준 설정에서는 `ResticBackupAlert`가 주석으로 들어 있습니다.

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
---
apiVersion: elwatch/v1alpha1
kind: Heartbeat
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
---
apiVersion: elwatch/v1alpha1
kind: ResticBackupAlert
spec:
  units:
    - restic-backup.service
  comms:
    - restic
  staleAfter: 26h
  maxRunTime: 48h
```

기준 설정은 restic 알림을 켜지 않습니다. restic이 없는 호스트에서 `ResticBackupAlert`를 켜 두면 에이전트를 처음 시작하고 `staleAfter`가 지난 뒤 백업 누락을 알리기 때문입니다. restic을 쓰는 호스트에서는 `deploy/config/elwatch.yaml` 끝의 주석을 풀고 유닛 이름을 맞춥니다. `ResticCheckAlert`는 기본 유닛이 없어 위 예시에 넣지 않았습니다.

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

필드가 없습니다. `spec`은 생략하거나 `{}`로 둡니다. 웹훅 URL은 `/run/elwatch/secrets/discord-webhook`에서 읽습니다.

### Heartbeat

필드가 없습니다. `spec`은 생략하거나 `{}`로 둡니다. 문서가 있으면 heartbeat를 켜고, Healthchecks.io ping URL을 `/run/elwatch/secrets/heartbeat-url`에서 읽습니다.

### SSHLoginAlert

| 필드 | 기본값 | 설명 |
|---|---|---|
| `units` | `[sshd.service]` | SSH 로그인 로그로 인정할 systemd 유닛입니다. 접미사까지 적은 실제 유닛 이름(`sshd.service`)이어야 합니다. |
| `comms` | `[sshd-session]` | 인정할 프로세스 이름(`_COMM`)입니다. |
| `exes` | `[/usr/libexec/openssh/sshd-session]` | 인정할 실행 파일 경로(`_EXE`, 절대 경로)입니다. |

### SecurityUpdateAlert

| 필드 | 기본값 | 설명 |
|---|---|---|
| `units` | `[dnf-automatic-notifyonly.service]` | dnf-automatic 출력으로 인정할 systemd 유닛입니다. 이름 규칙은 `SSHLoginAlert`와 같습니다. |
| `comms` | `[dnf-automatic]` | 인정할 프로세스 이름(`_COMM`)입니다. |

### UnitFailureAlert

| 필드 | 기본값 | 설명 |
|---|---|---|
| `ignore` | `[]` | 알리지 않을 유닛 이름입니다. 완전 일치이며 템플릿 인스턴스는 각각 적습니다. |

### ResticBackupAlert

| 필드 | 기본값 | 설명 |
|---|---|---|
| `units` | `[restic-backup.service]` | restic 백업을 실행하는 systemd 유닛입니다. 템플릿(`name@.service`)이 아닌 실제 유닛 이름이어야 합니다. |
| `comms` | `[restic]` | restic 출력으로 인정할 프로세스 이름(`_COMM`)입니다. 같은 유닛의 다른 프로세스(`ExecStartPre`의 `systemctl` 등) 출력은 무시합니다. |
| `staleAfter` | `26h` | 이 시간 동안 새 스냅샷이 없는 유닛마다 백업 누락을 알립니다. 모든 유닛에 같은 값을 씁니다. Go duration 형식(`26h`, `50h30m`)이며 `1h` 이상이어야 합니다. |
| `maxRunTime` | `48h` | 첫 restic 출력 뒤 이 시간이 지나도 끝나지 않으면 `아직 끝나지 않음`을 한 번 알립니다. 가장 오래 걸리는 백업보다 길게 잡습니다. 형식과 하한은 `staleAfter`와 같습니다. |

알림 종류입니다. 백업이 저장되었는지는 restic이 출력한 내용만으로 판단합니다.

- 스냅샷이 저장되면 스냅샷 ID, 파일·디렉터리 수, 추가 용량, 소요 시간을 알립니다. 스냅샷이 있는데 유닛이 실패로 끝났으면 `restic 백업: 스냅샷 저장, 유닛은 실패`를 경고로 알립니다. `ExecStartPost`가 실패했거나, 한 유닛에서 실행한 여러 백업 중 일부가 실패한 경우입니다. 스냅샷이 저장되었으므로 백업 누락 판단에서는 성공으로 셉니다.
- 읽지 못한 파일이 있어 restic이 종료 코드 3으로 끝나면 스냅샷 정보와 읽지 못한 파일을 경고로 알립니다. 스냅샷이 저장되었으므로 백업 누락 판단에서는 성공으로 셉니다.
- 스냅샷 없이 끝나면 `restic 백업 실패`로 알리고, restic의 에러 출력을 함께 보냅니다. 스냅샷 줄을 출력한 프로세스(journal `_PID`)가 그 뒤에 읽지 못한 파일 경고와 빈 줄 외의 줄을 또 출력하면 그 스냅샷은 인정하지 않습니다. restic은 스냅샷 줄 뒤에 그 경고 외에는 출력하지 않으므로, 뒤에 줄이 이어지면 그 스냅샷 줄은 restic이 에러 메시지에 옮긴 파일 이름 같은 텍스트일 수 있기 때문입니다. 다른 프로세스(예: `ExecStartPost`의 `restic forget`)의 줄은 스냅샷에 영향을 주지 않습니다. 재부팅으로 중단된 실행은 스냅샷 줄이 있어도 백업으로 세지 않습니다. 에러 출력이 길면 앞부분과 마지막 5줄만 보내고 그 사이는 `… 외 N줄`로 줄입니다.
- `maxRunTime`이 지나도 끝나지 않으면 `restic 백업: 아직 끝나지 않음`을 한 번 알립니다. 그 뒤에 끝나면 결과를 다시 알립니다. `maxRunTime`의 두 배가 지나면 그때까지의 출력은 버리므로, 결과 알림에는 그 뒤에 나온 출력만 들어갑니다.
- 백업 도중 호스트가 재부팅되면, 새 부팅의 journal 엔트리를 읽을 때 `restic 백업: 재부팅으로 중단`을 경고로 알립니다. systemd가 이 실행의 종료 메시지를 남기지 못하기 때문입니다.
- `staleAfter` 동안 새 스냅샷이 없으면 유닛마다 `restic 백업 누락`을 한 번 알리고, 그 유닛의 다음 백업은 `(누락 해소)`를 붙여 알립니다. 백업이 실행 중이어도 `staleAfter`가 지났으면 알립니다. 백업이 멈춰 있어도 알림이 늦어지지 않게 하기 위해서입니다. 다만 에이전트가 시작한 뒤 journal 끝까지 한 번 읽기 전과, 끝난 실행의 결과를 알리기 전 10초 동안은 판단을 미룹니다. 아직 처리하지 않은 스냅샷이 있을 수 있기 때문입니다.

restic 출력이 없는 실행은 알리지 않고 에이전트 로그에만 남깁니다. `ExecStartPre`에서 실패해 restic이 실행되지 않은 경우입니다. 에이전트가 백업 도중에 시작되어도 restic은 요약을 끝에 출력하므로 결과를 알립니다.

`ExecStartPre`와 `ExecStartPost`의 실패는 `UnitFailureAlert`가 유닛 실패로 알리므로, `UnitFailureAlert`를 켜 두고 restic 유닛을 `UnitFailureAlert.spec.ignore`에 넣지 마십시오. 넣거나 `UnitFailureAlert`를 끄면 `ExecStartPre` 실패는 `staleAfter` 뒤의 누락 알림으로만 알게 됩니다. 그 대신 유닛이 실패로 끝난 실행은 알림이 두 건 갑니다. restic 알림(`restic 백업 실패`, 종료 코드 3이면 `일부 파일 읽기 실패`, 스냅샷이 있으면 `스냅샷 저장, 유닛은 실패`)과 `UnitFailureAlert`의 유닛 실패 알림입니다. `Type=oneshot` 유닛에서 `ExecStartPost`는 `ExecStart`가 성공해야 실행되므로, `SuccessExitStatus=3`이 없으면 restic이 종료 코드 3으로 끝날 때 `ExecStartPost`도 실행되지 않습니다. 호스트 유닛 설정을 확인하십시오.

restic 출력은 root(`_UID` 0)가 stdout/stderr로 남긴 것만 인정합니다. 유닛을 `User=`로 다른 사용자로 실행하면, 출력 줄마다 `possible spoofed restic log` 경고 로그가 남고 스냅샷이 기록되지 않습니다. 백업이 정상이어도 `staleAfter` 뒤에 백업 누락 알림이 갑니다.

알림은 restic을 옵션 없이 텍스트 출력으로 실행한다고 전제합니다. 다음 경우에는 알림이 맞지 않습니다.

- `-q`: 출력이 없어 실행을 알리지 않고, `staleAfter` 뒤에 백업 누락을 알립니다.
- `--skip-if-unchanged`: 변경이 없어 스냅샷을 만들지 않은 실행을 `스냅샷 확인 안 됨`으로 알리고, 스냅샷이 기록되지 않아 백업 누락도 알립니다.
- `-v`: 추가로 출력되는 줄이 완료 알림 본문에 붙습니다.
- 래퍼 스크립트로 실행: journal의 `_COMM`이 스크립트 이름이 되므로 `comms`에 그 이름을 적어야 합니다. 커널이 `_COMM`을 15바이트로 자르므로 `comms` 항목은 15바이트 이하여야 하며, 더 길면 설정 검증이 에러를 냅니다. 긴 이름의 스크립트는 15바이트 이하로 짓습니다.

실행이 끝났는지는 systemd가 남기는 유닛 종료 메시지로 판단합니다. restic은 터미널이 아니면 백업 중에 진행 상황을 출력하지 않으므로, 실행 중인 백업은 끝나거나 `maxRunTime`의 두 배가 지나 버려지거나 재부팅으로 중단될 때까지 journal cursor 저장을 미룹니다. `아직 끝나지 않음`을 알린 뒤에도 마찬가지이므로, 그 사이 에이전트가 재시작하면 같은 실행의 `아직 끝나지 않음`과 그 사이 다른 알림이 다시 올 수 있습니다. `maxRunTime`은 에이전트가 첫 출력을 받은 뒤의 시간과 journal 시각으로 잰 시간 중 긴 쪽으로 판단하므로, 에이전트가 재시작해 같은 실행을 다시 읽어도 처음부터 다시 재지 않습니다. journald는 restic 출력과 종료 메시지를 따로 받아 순서가 바뀔 수 있으므로, 종료 메시지를 받은 뒤 10초 기다렸다가 알립니다.

마지막 스냅샷은 `stateDir`의 `restic-backup` 파일에 유닛별로 기록합니다 (ADR 0021). 기록이 없는 유닛은 에이전트가 시작한 시각부터 재고, 파일이 손상되었으면 모든 유닛을 그렇게 잽니다. 파일을 읽지 못하면 시작 시각부터 재고, 새로 기록할 것이 생길 때까지 파일은 그대로 둡니다. 그 뒤 다시 읽은 journal에서 이전 스냅샷이 나오면 그 스냅샷을 기록합니다. journal cursor를 이어 읽지 못하고 시작한 경우(cursor 파일이 없거나 손상되었거나 journal이 거부한 경우)에는 감시하지 않은 구간의 백업을 알 수 없으므로, 기록된 스냅샷과 호스트는 그대로 두고 시작 시각부터 잽니다.

### ResticCheckAlert

| 필드 | 기본값 | 설명 |
|---|---|---|
| `units` | 없음 (필수) | `restic check`를 실행하는 systemd 유닛입니다. `ResticBackupAlert`의 `units`와 겹칠 수 없습니다. |
| `comms` | `[restic]` | restic 출력으로 인정할 프로세스 이름(`_COMM`)입니다. |

check 유닛이 실패하면 restic의 에러 출력과 함께 알립니다. 성공하거나 restic 출력이 없으면 알리지 않고 에이전트 로그에만 남깁니다. 첫 출력 뒤 48시간이 지나도 끝나지 않으면 `restic check: 아직 끝나지 않음`을(96시간이 지나면 그때까지의 출력은 버리고, 그 뒤에 끝나면 결과를 알립니다), 재부팅으로 중단되면 `restic check: 재부팅으로 중단`을 한 번 알립니다.

## 기능 켜고 끄기

- `DiscordNotifier`는 필수입니다. 없으면 에러입니다.
- `Agent`는 기능이 아니므로 문서가 없으면 기본값을 씁니다.
- `Heartbeat`, `SSHLoginAlert`, `SecurityUpdateAlert`, `UnitFailureAlert`, `ResticBackupAlert`, `ResticCheckAlert`는 문서가 있어야 켜집니다. 문서를 지우면 꺼집니다. 기능을 끄려고 `units`, `comms`, `exes`를 빈 리스트로 적으면 에러이므로 문서를 지워 주십시오.
- 알림 kind(`SSHLoginAlert`, `SecurityUpdateAlert`, `UnitFailureAlert`, `ResticBackupAlert`, `ResticCheckAlert`)가 하나도 없으면 감시할 것이 없으므로 에러입니다.
- `Heartbeat` 문서를 지우면 quadlet의 heartbeat `Secret=` 줄도 지울 수 있습니다.

## secret 파일

secret 파일 경로는 고정이며 YAML에 적지 않습니다. quadlet의 `Secret=` 줄이 podman secret을 이 경로에 마운트합니다.

| 용도 | 컨테이너 안 경로 | podman secret 이름 |
|---|---|---|
| Discord 웹훅 URL | `/run/elwatch/secrets/discord-webhook` | `elwatch-discord-webhook` |
| Healthchecks.io ping URL | `/run/elwatch/secrets/heartbeat-url` | `elwatch-heartbeat-url` |

```ini
Secret=elwatch-discord-webhook,type=mount,uid=10001,gid=10001,mode=0400,target=/run/elwatch/secrets/discord-webhook
```

podman secret 이름을 바꾸면 `Secret=` 줄의 첫 값만 바꿉니다. `target`은 바꾸지 않습니다. secret 값은 에러와 로그에 나오지 않습니다.

## 검증 규칙

- `apiVersion`은 `elwatch/v1alpha1`이어야 합니다. 모르는 `kind`, 모르는 키(최상위와 `spec` 모두), 중복 키는 에러입니다.
- 같은 `kind`가 두 번 나오면 에러입니다.
- `units`, `comms`, `exes`는 빈 리스트일 수 없고, 항목은 비어 있지 않아야 하며 제어 문자를 포함할 수 없습니다. `comms` 항목은 15바이트 이하여야 합니다.
- 경로(`journalDir`, `stateDir`, `exes` 항목)는 절대 경로이고 제어 문자를 포함할 수 없습니다.
- `units`와 `ignore` 항목은 올바른 systemd 유닛 이름이어야 합니다. 접미사가 없는 이름(`sshd`)과 인스턴스 없는 템플릿(`sshd@.service`)은 어떤 로그와도 일치하지 않으므로 에러입니다.
- `staleAfter`와 `maxRunTime`은 `1h` 이상의 Go duration이어야 합니다.
- 에러에는 필드 이름, 줄 번호, 허용되는 값이 나옵니다. 잘못 붙여 넣은 비밀 값이 로그에 남지 않도록 입력한 값과 키 이름은 나오지 않습니다.

## 명령

```text
elwatch [run] [-f FILE]          에이전트 실행 (기본 -f /etc/elwatch/elwatch.yaml)
elwatch validate [-f FILE]       설정 검증
```

모든 kind를 기본값으로 적은 기준 설정은 `deploy/config/elwatch.yaml`입니다. restic 알림은 주석으로 들어 있습니다.

알 수 없는 명령은 사용법을 출력하고 종료 코드 2로 끝납니다.

### validate

설정 파일의 구문과 내용만 검증합니다. secret 파일은 열지 않으므로 secret이 없어도 실행할 수 있습니다. 성공하면 켜지는 기능을 나열하고 `configuration is valid`를 출력합니다. 실패하면 에러를 출력하고 종료 코드 1로 끝납니다.

```sh
elwatch validate -f deploy/config/elwatch.yaml
```

컨테이너 이미지로 실행할 때는 네트워크, capability, 쓰기 가능한 루트 파일시스템 없이 설정 디렉터리만 읽기 전용으로 마운트합니다.

```sh
sudo podman run --rm --network=none --cap-drop=all --read-only \
  --security-opt=no-new-privileges \
  -v /etc/elwatch:/etc/elwatch:ro \
  ghcr.io/jhyeok1023/elwatch@sha256:<digest> validate
```

이 명령은 기본 `container_t` 타입으로 실행되므로 서비스의 `elwatch.process`가 설정 파일을 읽을 수 있는지는 확인하지 않습니다. 그 확인은 서비스를 시작한 뒤 아래 "호스트 설치 절차"의 AVC 확인으로 합니다. `container_t`로 읽기가 거부되면 `sudo ausearch -m AVC,USER_AVC -ts recent`로 확인해 주십시오.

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

`elwatch.cil`은 바꾸지 않습니다. 이 정책이 `container_file_t` 읽기를 이미 허용하고, MCS 카테고리가 없는 파일(`s0`)도 읽을 수 있을 것으로 봅니다.

### SELinux 판단과 확인되지 않은 점

`container_file_t`, 레벨 `s0`인 `/etc/elwatch`는 SELinux 수준에서 다른 `container_t` 컨테이너도 읽고 쓸 수 있는 것으로 봅니다. 그런 컨테이너의 쓰기를 막는 것은 DAC(`root:root`, `0644`)와, 그 컨테이너가 `/etc/elwatch`를 마운트하는지 여부뿐입니다. 설정 파일을 바꾸거나 지우면 알림이 꺼질 수 있으므로, `/etc/elwatch`를 다른 컨테이너에 쓰기 가능하게 마운트하지 마십시오.

이 판단과, `elwatch.process`가 `s0` 파일을 읽을 수 있는지는 호스트에서 확인하지 않았습니다. 아래 명령으로 확인해 주십시오(`sesearch`는 `setools-console` 패키지에 있습니다). 결과가 위 판단과 다르면 정책이나 라벨을 바꾸기 전에 결과를 기록하고 검토합니다.

```sh
sudo sesearch -A -s container_t -t container_file_t -c file -p write
sudo sesearch -A -s elwatch.process -t container_file_t -c file -p read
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
sudo podman run --rm --network=none --cap-drop=all --read-only \
  --security-opt=no-new-privileges \
  -v /etc/elwatch:/etc/elwatch:ro \
  ghcr.io/jhyeok1023/elwatch@sha256:<digest> validate
sudo systemctl restart elwatch.service
```

## 환경변수에서 옮기기

`ELWATCH_*` 환경변수는 더 이상 읽지 않으므로 quadlet의 `Environment=` 줄은 지워 주십시오. 동작이 하나 바뀝니다. 이전에는 모든 기능이 항상 켜졌지만 이제는 문서가 있는 기능만 켜집니다. 표에는 v0.1.1이 읽던 변수만 있습니다.

| 환경변수 | kind / 필드 |
|---|---|
| `ELWATCH_JOURNAL_DIR` | `Agent.spec.journalDir` |
| `ELWATCH_STATE_DIR` | `Agent.spec.stateDir` |
| `ELWATCH_LOG_LEVEL` | `Agent.spec.logLevel` |
| `ELWATCH_DISCORD_WEBHOOK_FILE` | `DiscordNotifier` 문서 (경로는 `/run/elwatch/secrets/discord-webhook`로 고정. v0.1.1의 quadlet은 `/run/elwatch/discord-webhook`이었으므로 `Secret=`의 `target=`도 바꿔야 합니다) |
| `ELWATCH_SSH_UNITS` | `SSHLoginAlert.spec.units` |
| `ELWATCH_SSH_COMMS` | `SSHLoginAlert.spec.comms` |
| `ELWATCH_SSH_EXES` | `SSHLoginAlert.spec.exes` |
| `ELWATCH_SECUPDATE_UNITS` | `SecurityUpdateAlert.spec.units` |
| `ELWATCH_SECUPDATE_COMMS` | `SecurityUpdateAlert.spec.comms` |

## 디렉터리 설정과 secret 이름에서 옮기기

설정 형식의 이전 버전(ADR 0013)에서 바뀐 점입니다 (ADR 0015).

- 기본 경로가 `/etc/elwatch`(디렉터리)에서 `/etc/elwatch/elwatch.yaml`(파일)로 바뀝니다. 디렉터리에 파일을 나눠 두었다면 하나로 합칩니다. `-f`에 디렉터리를 주면 에러입니다.
- `DiscordNotifier.spec.webhookURLSecret`과 `Heartbeat.spec.pingURLSecret`은 없어졌고, 남아 있으면 모르는 키로 에러입니다. 지워 주십시오.
- quadlet의 `Secret=` target이 바뀝니다. v0.1.1에서 올리면 discord는 `/run/elwatch/discord-webhook`에서 `/run/elwatch/secrets/discord-webhook`으로 바뀌고, heartbeat는 `/run/elwatch/secrets/heartbeat-url`입니다. `deploy/quadlet/elwatch.container`를 다시 설치합니다. podman secret 이름은 그대로입니다.
- `config default` 명령은 없어졌습니다. 기준 설정은 `deploy/config/elwatch.yaml`입니다.
