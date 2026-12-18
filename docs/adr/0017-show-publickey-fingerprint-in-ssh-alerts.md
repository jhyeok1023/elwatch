# 0017. SSH 로그인 알림에 검증된 키 fingerprint만 표시

- Status: accepted
- Date: 2026-12-17

## Context

SSH 로그인 알림에 어떤 키로 로그인했는지를 보여 주려 한다. sshd는 publickey 로그인의 `Accepted` 줄 끝에 `ssh2: <키 종류> SHA256:<fingerprint>`를 남기고, 인증서면 그 뒤에 `ID <key_id> (serial N) CA <CA 키 종류> <CA fingerprint>`를 붙인다. 알림은 Discord로 나가므로 채널 구성원 모두가 볼 수 있다. 공개키는 공개된 경우가 많아, fingerprint를 공개키와 맞춰 보면 누가 언제 어느 서버에 들어오는지 추적할 수 있다. 인증서 key_id는 서명할 때 정하는 자유 문자열이라 이메일이나 사번이 들어갈 수 있고, 공백이 들어갈 수 있어 뒤따르는 CA 정보를 위조한 것처럼 보이게 만들 수 있다.

- 인증서 key_id와 CA fingerprint도 표시: 개인정보가 노출될 수 있고 key_id 때문에 파싱이 모호해 기각.
- `authorized_keys`를 읽어 fingerprint를 사용자 이름이나 키 주석으로 바꿈: 홈 디렉터리 마운트와 SELinux 정책 확대가 필요하고, 에이전트가 침해되면 모든 키 목록이 드러나 기각.
- fingerprint를 파싱하지 못하면 "형식 확인 필요" 원문 알림으로 보냄: sshd가 키 정보 형식을 바꾸면 정상 로그인이 모두 원문 알림이 되어 기각.

## Decision

publickey 로그인에서 키 종류가 허용 목록에 있고 형식이 `SHA256:` 뒤 base64 43자인 키 자신의 fingerprint만 알림에 표시하고, 검증에 실패하면 로그인 알림은 그대로 보내며 키 항목만 "확인 불가"로 표시한다.

## Consequences

- 같은 계정을 여러 사람이 쓰더라도 어떤 키로 들어왔는지 구분할 수 있고, 회수했어야 할 키의 사용이 드러난다.
- fingerprint는 키를 식별할 뿐 사람을 식별하지 않는다. 공유되거나 유출된 키는 구분할 수 없다.
- fingerprint가 Discord로 나가므로 채널 구성원은 공개키와 대조해 접속자를 추정할 수 있다.
- 추가 권한, 마운트, SELinux 정책 변경은 없다.
- 키 종류 다음 토큰만 fingerprint로 읽으므로 인증서 key_id는 결과에 영향을 주지 않는다.
- `Accepted` 줄만 처리하므로 `AuthenticationMethods`로 여러 인증 방식을 요구하면 키 정보가 `Partial` 줄에만 남아 키 항목이 표시되지 않는다(publickey가 마지막 방식이면 표시된다).
- `FingerprintHash md5`를 설정했거나 키 정보 뒤에 예상하지 않은 문구가 붙으면 "확인 불가"로 표시된다.
- 후속: 대상 RHEL 10 호스트에서 일반 키, 보안 키(-SK), 인증서 로그인의 실제 journal 메시지로 형식을 확인한다.
