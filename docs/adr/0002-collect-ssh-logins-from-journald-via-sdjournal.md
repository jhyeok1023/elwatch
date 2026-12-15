# 0002. SSH 로그인을 sdjournal로 호스트 journal에서 수집

- Status: accepted
- Date: 2026-12-15

## Context

에이전트는 컨테이너 안에서 호스트의 sshd 로그인 기록을 읽어야 한다. 로그 내용은 외부 영향을 받을 수 있어 출처 확인이 필요하다.

- 컨테이너 안에서 `journalctl -o json -f` 실행: 장시간 실행되는 외부 프로세스가 필요하고 외부 호출 timeout 원칙과 맞지 않아 기각.
- `/var/log/secure` tail: rsyslog 설치와 로테이션 처리가 필요하고 텍스트에는 journald 신뢰 필드가 없어 기각.

## Decision

`github.com/coreos/go-systemd/sdjournal`로 호스트 journal 파일을 직접 읽고, `_UID`, `_SYSTEMD_UNIT`, `_COMM` 같은 journald 신뢰 필드로 출처를 확인한 뒤에만 `MESSAGE`를 파싱한다.

## Consequences

- 외부 프로세스 없이 읽고, 일반 유저가 `logger`로 위조한 로그를 신뢰 필드로 거를 수 있다.
- cgo와 libsystemd(dlopen)가 필요해 정적 바이너리나 scratch 이미지를 쓸 수 없다. 이미지에 호스트 journal 형식을 읽을 수 있는 systemd-libs가 있어야 한다.
- 의존성 `go-systemd`가 추가된다.
- 후속: 호스트 `/var/log/journal`, `/run/log/journal`, `/etc/machine-id`를 ro 마운트할 때 SELinux 거부 여부를 Rocky 10에서 확인한다. journald 파일을 `:z`로 재라벨하지 않는다.
