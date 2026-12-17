# 0011. systemd 유닛 실패를 PID 1의 journal 엔트리로 감지

- Status: accepted
- Date: 2026-12-17

## Context

호스트의 systemd 유닛이 실패하면 알림을 보내야 한다. 에이전트는 rootful quadlet 안에서 비root 유저와 systemd-journal 그룹으로 실행되고(0004), 호스트 journal을 읽기 전용으로 마운트해 sdjournal로 읽는다(0002). 커서 리더는 이미 `init.scope`(PID 1)의 엔트리를 읽는다(0003).

systemd 257(EL10)의 PID 1은 유닛 타입과 관계없이 유닛이 실패하면 `MESSAGE_ID=d9b373ed55a64feb8242e02dbe79a49c`("Failed with result '...'") 엔트리를 남기고, 구조화 필드 `UNIT`, `INVOCATION_ID`, `UNIT_RESULT`를 함께 기록한다. 서비스는 `Restart=` 재시작 여부와 관계없이 실패할 때마다 이 엔트리를 남긴다.

- D-Bus로 `org.freedesktop.systemd1`의 유닛 상태 변경 구독: 시스템 버스 소켓 마운트, 추가 SELinux 허용, 버스 접근 권한이 필요해 기각.
- 컨테이너 안에서 `systemctl --failed` 주기 실행: 호스트 systemd에 접근해야 하고 주기 사이의 실패와 재시작으로 회복된 실패를 놓쳐 기각.
- `SD_MESSAGE_UNIT_FAILED`(`be02cf68...`) 사용: 시작 작업(job)의 실패만 나타내고 실행 중 종료한 서비스는 포함하지 않아 기각.

## Decision

호스트 journal에서 `_PID=1`, `_UID=0`, `_COMM=systemd`, `_SYSTEMD_UNIT=init.scope`, `_TRANSPORT=journal`인 `MESSAGE_ID=d9b373ed55a64feb8242e02dbe79a49c` 엔트리만 유닛 실패로 보고, `UNIT`과 `UNIT_RESULT`를 검증한 뒤 유닛, 결과, 호스트, 시각을 알리며, `ELWATCH_UNITFAIL_IGNORE`에 적은 유닛은 알리지 않는다.

## Consequences

- 권한, 마운트, SELinux 정책을 바꾸지 않는다. 기존 리더와 커서(0005), 재시도(0009)를 그대로 쓴다.
- 신뢰 필드로 출처를 확인하므로 일반 유저가 `logger`나 `sd_journal_send`로 위조한 엔트리는 알리지 않고 경고 로그만 남긴다.
- 시스템 매니저의 유닛만 대상이다. 유저 매니저(`user@.service`)의 유닛(`USER_UNIT`)은 알리지 않는다.
- 종료 코드와 시그널은 알림에 넣지 않는다. 원인은 호스트에서 `journalctl -u <unit>`으로 확인한다.
- 에이전트 자신(`elwatch.service`)의 실패는 알릴 수 없다.
- 제외 목록은 유닛 이름 완전 일치만 지원한다. 템플릿 인스턴스는 인스턴스마다 적어야 한다.
