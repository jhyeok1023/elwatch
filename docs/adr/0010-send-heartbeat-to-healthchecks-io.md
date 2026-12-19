# 0010. Healthchecks.io로 에이전트 heartbeat 전송

- Status: superseded by 0023
- Date: 2026-12-17

## Context

에이전트가 멈추거나 호스트가 다운되거나 알림 전송이 막혀도(0009) Discord 알림만으로는 알 수 없다. 알림이 없는 상태가 "이벤트 없음"인지 "감시 중단"인지 구분되지 않는다. 운영 대상 서버는 한 대이고, 필요한 체크는 에이전트 하나다.

Healthchecks.io는 period와 grace를 최소 60초까지 설정할 수 있다. 체크당 분당 5회를 넘는 ping은 기록되지 않을 수 있다. ping URL에는 인증이 없다.

- Discord 웹훅으로 heartbeat 전송: 웹훅 폐기와 Discord 장애를 감지하지 못해 기각.
- 셀프호스팅(Healthchecks, Uptime Kuma): 같은 호스트에 두면 함께 멈추고, 별도 서버는 운영 부담이 늘어 기각.
- Dead Man's Snitch: 무료 플랜의 최소 주기가 1시간이라 감지가 늦어 기각.

## Decision

에이전트는 시작하고 1분이 지난 뒤부터 1분마다 Healthchecks.io 체크(Period 1분, Grace 5분)에 성공 ping을 보내고, 알림 전송이 첫 실패 후 1분 넘게 막히면 막힌 동안 1분마다 `/fail`을 보내며, ping URL을 읽지 못하면 시작하지 않는다.

## Consequences

- 에이전트나 호스트가 멈추면 약 6분 안에 Healthchecks.io가 Discord가 아닌 채널로 알린다.
- 웹훅 폐기와 Discord 장애처럼 전송이 막힌 상태를 약 1분 뒤에 알 수 있다. 1분 안에 풀리는 일시 오류는 알리지 않는다.
- 시작 직후에는 ping을 보내지 않는다. 시작 직후 실패해 재시작을 반복하는 에이전트가 정상으로 보이지 않게 하기 위해서다. 새로 만든 체크는 첫 ping까지 new 상태로 남는다.
- 정상 종료할 때 신호를 보내지 않는다. 재시작은 grace 안에 끝나 알림이 없고, 계획된 점검은 대시보드에서 체크를 pause한다. pause된 체크는 다음 ping에 up으로 돌아온다.
- 외부 SaaS에 의존한다. ping URL은 비밀 값이라 유출되면 다른 곳에서 ping을 보내 에이전트 중단을 숨길 수 있다. podman secret으로 주입하고 로그와 에러에 남기지 않는다.
- ping은 HTTPS POST로 보내고 timeout은 10초다. 요청 안에서 재시도하지 않고 다음 주기에 다시 보낸다.
- `hc-ping.com:443` 연결은 0007의 `http_port_t` `name_connect` 규칙에 기댄다. 대상 호스트에서 AVC 거부가 없는지 확인해야 한다.
- 후속: 배포 시 체크를 만들고 "Only POST"를 켠다.
