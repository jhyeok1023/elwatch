# 0015. 설정은 고정 secret 경로를 쓰는 YAML 파일 하나

- Status: accepted
- Date: 2026-12-17

## Context

0013은 `apiVersion`/`kind`/`spec` YAML 리소스로 설정을 바꾸면서 `-f`에 파일 또는 디렉터리를 받고, 디렉터리의 여러 파일을 합치며 파일 간 중복 kind를 검출했다. `config default` 서브커맨드가 기본 설정을 출력했고, YAML에 podman secret 이름을 적으면 `/run/elwatch/secrets/<이름>`을 읽었다. 코드 리뷰(2026-12-17)는 단일 서버에서 파일 하나로 운영하는 배포에 비해 이 세 가지가 불필요하다고 보았다. 기본 설정이 코드, `config default` 출력, `deploy/config/elwatch.yaml` 세 곳에 중복되었고, YAML의 secret 이름과 quadlet `Secret=` target은 사람이 맞춰야 했다.

- 디렉터리 병합 유지: 파일 순서, 숨김 파일, 심볼릭 링크 규칙이 필요해 단일 서버 운영에 비해 과하므로 기각.
- `config default` 유지: 기본 설정이 예제 파일과 중복되어 기각.
- secret 이름 간접 참조 유지: YAML의 이름과 quadlet `Secret=` target을 사람이 맞춰야 해 기각.
- YAML에 secret 파일 경로 적기: 간접 참조와 같은 불일치가 생겨 기각.

## Decision

설정은 기능별 kind의 YAML 리소스(`apiVersion`/`kind`/`spec`)를 담은 파일 하나(`-f`, 기본 `/etc/elwatch/elwatch.yaml`)로 하고, secret 파일 경로는 `/run/elwatch/secrets/discord-webhook`과 `/run/elwatch/secrets/heartbeat-url`로 고정한다.

## Consequences

- `-f`에 디렉터리를 주면 에러다. 기본 경로가 `/etc/elwatch`에서 `/etc/elwatch/elwatch.yaml`로 바뀐다. 디렉터리에 파일을 나눠 둔 사용자는 하나로 합쳐야 한다.
- `DiscordNotifier.spec.webhookURLSecret`과 `Heartbeat.spec.pingURLSecret`이 없어진다. 남아 있으면 모르는 키로 에러다. `Heartbeat` 문서가 있으면 heartbeat가 켜진다.
- quadlet `Secret=` target이 고정 경로로 바뀌므로 기존 사용자는 quadlet 파일을 다시 설치해야 한다. podman secret 이름 `elwatch-discord-webhook`, `elwatch-heartbeat-url`은 그대로다.
- `config default`가 없어진다. 기준 설정은 `deploy/config/elwatch.yaml` 하나이고, 테스트가 이 파일을 읽어 모든 기능이 켜지는지 확인한다.
- 모르는 키 검출은 리플렉션 대신 yaml 디코더의 `KnownFields`로 한다. 설정 에러에는 입력한 값과 키 이름을 넣지 않는다.
- quadlet은 SELinux 라벨 규칙(0014)이 디렉터리에 걸려 있으므로 파일이 아니라 `/etc/elwatch` 디렉터리를 계속 마운트한다.
- secret 경로를 바꾸려면 코드를 바꿔야 한다.
- 0013의 나머지 결과(`go.yaml.in/yaml/v3` 파서, 문서가 있는 기능만 켜는 규칙, `DiscordNotifier` 필수, 환경변수 제거)는 그대로다.
