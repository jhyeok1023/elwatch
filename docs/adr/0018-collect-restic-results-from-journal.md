# 0018. restic 결과를 journal의 서비스 출력과 유닛 종료 메시지로 수집

- Status: accepted
- Date: 2026-12-17

## Context

호스트는 restic을 systemd 서비스와 타이머(`restic-backup.service`)로 실행한다. 서비스는 `ExecStartPre`에서 forgejo를 멈추고, `restic backup --tag ... --files-from /etc/restic/include`를 실행한 뒤, `ExecStartPost`에서 forgejo를 다시 띄운다. 출력은 `--json` 없이 사람이 읽는 텍스트다.

restic 0.20.0은 출력이 터미널이 아니면 백업 중에 진행 상황을 출력하지 않고, 끝날 때 요약(`Files:`, `Dirs:`, `Added to the repository:`, `processed ...`, `snapshot ... saved`)을 출력한다. 0003의 유휴 시간 기준 종료 판단은 긴 백업을 중간에 끝난 것으로 본다.

- 에이전트가 `restic snapshots`로 저장소 조회: 저장소 비밀번호와 저장소 접근 권한이 에이전트에 필요해 기각.
- 호스트 유닛을 `--json`으로 변경: 호스트 설정 변경이 필요해 이번에는 채택하지 않음.
- 유휴 시간으로 종료 판단: 백업 중 출력이 없어 기각.

## Decision

restic 유닛의 출력을 0002의 journal 리더로 `_SYSTEMD_INVOCATION_ID` 단위로 모으고, PID 1이 남기는 유닛 종료 메시지(성공 `7ad2d189...`, 실패 `d9b373ed...`)로 실행의 끝과 결과를 판단해 알린다.

## Consequences

- 에이전트에 restic 비밀번호, 저장소 접근, 추가 권한이 필요 없다.
- 알림은 restic 출력만으로 판단한다. 출력이 없는 실행(`ExecStartPre` 실패, 에이전트 시작 전에 시작된 실행)은 알리지 않고, `ExecStartPre`와 `ExecStartPost`의 실패는 `UnitFailureAlert`가 알린다.
- journald는 서비스 출력과 PID 1 메시지를 다른 소켓으로 받아 순서가 바뀔 수 있다. 종료 메시지 뒤 10초를 기다렸다가 알리고, 이미 알린 실행의 늦은 줄은 버린다.
- 텍스트 형식은 restic 0.20.0을 별도 환경에서 실행해 확인했다. 대상 호스트의 restic 버전과 journal 필드(`_COMM`, `_UID`, `_TRANSPORT`)는 확인하지 않았다. 모르는 줄은 버리지 않고 알림 본문에 보낸다.
- 백업이 진행되는 동안 journal cursor 저장을 미루므로, 그사이 에이전트가 재시작하면 그 구간의 다른 알림이 중복될 수 있다.
- 시작 후 `maxRunTime`(기본 48시간)이 지나도 끝나지 않은 실행은 "아직 끝나지 않음"으로 한 번 알리고 cursor 저장을 막지 않는다. 그 뒤 끝나면 결과를 다시 알리며, 두 배가 지나면 버린다.
- 후속: 대상 호스트에서 `journalctl -u restic-backup.service -o json`으로 필드와 출력 형식을 확인한다.
