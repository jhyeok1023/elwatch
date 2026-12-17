# 0014. 설정 디렉터리를 semanage fcontext로 라벨링해 읽기 전용 마운트

- Status: accepted
- Date: 2026-12-17

## Context

설정 파일(0013)을 호스트의 `/etc/elwatch`에서 컨테이너로 전달해야 한다. 호스트의 `/etc` 파일은 `etc_t`이고, 컨테이너는 전용 타입 `elwatch.process`로 실행된다(0007). 이 정책은 `container_file_t` 읽기를 이미 허용한다.

- 볼륨의 `:Z`: 파일 xattr만 바꾸고 `file_contexts`에는 남지 않아 `restorecon`이나 전체 재레이블이 되돌리고, podman이 호스트 파일의 레이블을 바꾼다. 기각.
- 설정 파일을 podman secret으로 전달: secret은 비밀 값을 위한 기능이고 수정하려면 secret을 다시 만들어야 해서 기각.
- `elwatch.cil`에 `etc_t` 읽기 규칙 추가: `etc_t`로 라벨링된 `/etc` 전체로 허용 범위가 넓어져 기각.

## Decision

호스트의 `/etc/elwatch`를 `semanage fcontext -a -t container_file_t`와 `restorecon`으로 라벨링하고, 재레이블 옵션 없이 `Volume=/etc/elwatch:/etc/elwatch:ro`로 마운트한다.

## Consequences

- 정책을 바꾸지 않는다. 레이블은 `file_contexts` 규칙으로 저장되어 `restorecon`과 재레이블 뒤에도 유지된다.
- 호스트에서 한 번 `semanage fcontext`와 `restorecon`을 실행해야 한다. 되돌리려면 `semanage fcontext -d` 뒤에 `restorecon`을 실행한다.
- MCS 카테고리가 없는(`s0`) 파일을 `elwatch.process`가 읽을 수 있는지는 호스트에서 확인하지 않았다. 시작 뒤 `ausearch -m AVC,USER_AVC -ts recent`로 확인해야 하고, 거부가 있으면 정책을 다시 검토한다.
- 이 디렉터리의 파일은 `container_t` 타입의 다른 컨테이너도 읽을 수 있다. 설정에는 비밀 값이 없으므로 허용한다.
- 마운트는 `:ro`이므로 에이전트는 설정을 쓰지 못한다.
