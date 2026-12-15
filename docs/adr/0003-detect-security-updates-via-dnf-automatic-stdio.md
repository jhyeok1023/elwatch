# 0003. 보안 업데이트를 dnf-automatic stdio 출력으로 감지

- Status: accepted
- Date: 2026-12-15

## Context

컨테이너 안의 dnf는 호스트 rpmdb를 보지 못한다. Rocky Linux 10은 dnf4 기반이며 dnf-automatic을 제공한다.

- 컨테이너에서 `dnf --installroot`로 호스트 조회: 호스트 루트 마운트, 캐시 쓰기 경로, 레포 설정, 네트워크가 필요해 기각.
- dnf-automatic command emitter로 spool 파일 작성: emitter가 셸 명령을 실행하고 호스트에 쓰기 디렉터리와 스크립트가 추가되어 기각.
- dnf-automatic motd emitter 파일 감시: 가능하나 0002의 journal 리더를 재사용할 수 없어 기각.

## Decision

호스트 dnf-automatic을 `upgrade_type = security`, `apply_updates = no`, `emit_via = stdio`로 운영하고, 에이전트는 서비스 출력이 남은 호스트 journal을 0002의 리더로 읽어 `_SYSTEMD_INVOCATION_ID` 단위로 묶어 알린다.

## Consequences

- 호스트에 추가 스크립트나 공유 쓰기 디렉터리가 없고, 에이전트에 패키지 관리 권한이 필요 없다.
- 출력은 사람이 읽는 텍스트라 패키지·advisory 추출은 실제 출력 샘플 확보 후 구현한다.
- 실행 종료 판단은 우선 유휴 시간 기준이다.
- 후속: Rocky 10에서 dnf-automatic 유닛 이름과 출력 형식을 확인한다.
