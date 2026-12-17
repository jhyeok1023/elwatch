# 0013. 기능별 kind의 YAML 리소스로 에이전트 설정

- Status: superseded by 0015
- Date: 2026-12-17

## Context

설정은 `ELWATCH_*` 환경변수로만 받고 quadlet의 `Environment=` 줄로 넣었다. 모든 기능이 항상 켜져 있어 기능을 고르는 방법이 없었고, 비밀 값 파일은 경로로 지정했다. kubectl처럼 `apiVersion`/`kind`/`spec` 리소스를 `-f`로 넘기고 검증 명령을 제공하는 설정 파일이 필요했다.

- `sigs.k8s.io/yaml`: 의존성이 더 늘고 JSON을 거치므로 에러에서 줄 번호가 사라져 기각.
- `gopkg.in/yaml.v3`: 저장소가 archived 되어 기각.
- 모든 설정을 한 문서에 두기: 기능이 늘수록 길어져 기각.
- 환경변수를 YAML과 함께 유지: 설정 출처가 둘이 되어 우선순위 규칙이 필요해 기각.
- YAML에 secret 파일 경로 적기: kubectl 방식이 아니고 경로와 quadlet의 secret 이름이 어긋날 수 있어 기각.
- podman 소켓으로 secret 조회: 호스트 root에 상당하는 접근이 필요해 기각.

## Decision

환경변수 대신 기능별 kind의 YAML 리소스(`apiVersion`/`kind`/`spec`)로 에이전트를 설정한다.

## Consequences

- 파서는 `go.yaml.in/yaml/v3`를 쓴다.
- 기능 kind의 문서가 없으면 그 기능을 끈다. `DiscordNotifier`는 필수다.
- 비밀 값은 podman secret 이름으로 참조하고 `/run/elwatch/secrets/<이름>`에서 읽는다.
- 동작이 바뀐다. 기능은 문서가 있을 때만 켜지고 이전에는 모든 기능이 항상 켜졌다. 배포는 설정 파일을 함께 제공해야 한다.
- 설정 출처가 YAML 하나이고, 모르는 키와 중복 키는 에러이며, 줄 번호가 포함된 에러를 얻는다. `validate`로 시작 전에 검증할 수 있다.
- 의존성이 하나 늘어난다.
- YAML의 secret 이름과 quadlet의 `Secret=` target이 일치해야 하며, 일치는 사용자가 지켜야 한다.
- 에이전트는 podman 소켓에 접근하지 않는다.
- 0011이 언급한 `ELWATCH_UNITFAIL_IGNORE`는 `UnitFailureAlert.spec.ignore`로 바뀐다.
- 설정 파일 전달 방식은 0014에서 정한다.
