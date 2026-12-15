# 0006. 실행 이미지로 ubi10-minimal 사용

- Status: accepted
- Date: 2026-12-15

## Context

sdjournal은 cgo와 libsystemd를 쓰므로 실행 이미지에 호스트 journal 형식을 읽을 수 있는 systemd-libs와 TLS용 CA 인증서가 있어야 한다. UBI 10 저장소에는 호스트(Rocky Linux 10)와 같은 systemd-libs-257-33이 있다.

- Google distroless: libsystemd가 없고, 다른 배포판의 glibc 또는 systemd 버전과 섞여 호환성 위험이 있어 기각.
- scratch에 `dnf --installroot`: ca-certificates 의존성 때문에 bash와 coreutils가 함께 설치되어 셸을 없애지 못해 기각.
- ubi10-micro에 `dnf --installroot`: 기본 이미지의 rpmdb와 추가 설치분을 하나로 유지하고 빌드 이미지와 태그를 맞추는 관리가 필요하며, 셸은 그대로 남아 기각.

## Decision

빌드 단계는 ubi10/ubi, 실행 단계는 같은 마이너 버전 태그의 ubi10/ubi-minimal에 microdnf로 systemd-libs와 ca-certificates를 설치해 사용한다.

## Consequences

- 패키지 추가와 보안 업데이트가 표준 방식이라 rpmdb가 일관되고 취약점 스캐너가 패키지를 인식한다.
- micro보다 이미지가 크고 microdnf, rpm이 포함되어 스캐너 경고가 늘어난다.
- 비root 실행, 읽기 전용 루트 파일시스템, capability 제거로 런타임 공격 표면을 줄인다.
- 실행 이미지만 바꾸면 되므로 나중에 micro로 옮기는 비용이 작다.
