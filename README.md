# ELWatch

RHEL 계열 서버용 보안 알림 에이전트

## Features

- [x] SSH 접속 알림
- [x] 보안 업데이트 알림 (dnf)
- [ ] restic 백업 알림
- [ ] systemd unit 실패 알림
- [ ] 설정 변조 알림
- [ ] 사용자 생성 알림
- [ ] YAML로 설정파일 구성

### 알림 플랫폼

- [ ] 에이전트 heartbeat (custom)
- [x] Discord

## 지원 플랫폼

- RHEL 10(EL10) or compatible
- OpenSSH 9.8 or newer

## 요구사항

- go1.27.5

## License

This project is licensed under the [BSD-3-Clause](LICENSE) license.
