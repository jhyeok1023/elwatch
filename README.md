# ELWatch

RHEL 계열 서버용 보안 알림 에이전트

> 개인 서버 운영을 목적으로 만든 도구입니다. 별도의 지원은 제공하지 않으며, 필요한 경우 fork 해서 사용해 주십시오.  
> 해당 도구 사용으로 발생한 문제에 대해서는 책임지지 않습니다.

## 기능

- [x] SSH 접속 알림
- [x] 보안 업데이트 알림 (dnf)
- [ ] restic 백업 알림
- [x] systemd unit 실패 알림
- [ ] 설정 변조 알림
- [ ] 사용자 생성 알림
- [x] YAML로 설정파일 구성

### 알림 플랫폼

- [x] 에이전트 heartbeat (Healthchecks.io)
- [x] Discord

## 문서

- [설정](docs/configuration.md): YAML 설정 파일 형식과 설치 절차
- [배포 가이드](docs/deploy.md)

## 지원 플랫폼

- RHEL 10(EL10) or compatible
- OpenSSH 9.8 or newer

## 요구사항

- go1.27.5

## 라이선스

이 프로젝트는 [BSD-3-Clause](LICENSE) 라이선스로 배포됩니다. 릴리스 이미지에 포함된 Go 의존성의 라이선스 고지문은 이미지의 `/licenses/third_party`에 있습니다.
