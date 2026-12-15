# ELWatch

RHEL 계열 서버용 보안 알림 에이전트

## Supported platforms

0.1.0은 RHEL 10 계열(EL10)만 지원한다. 로그인 감지 기본값이 인증을 `sshd-session`이 기록하는 OpenSSH 9.8 이상을 전제로 하므로, 그보다 낮은 버전에서는 로그인 알림이 오지 않는다.

## Requirements

- go1.27.5

## License

This project is licensed under the [BSD-3-Clause](LICENSE) license.
