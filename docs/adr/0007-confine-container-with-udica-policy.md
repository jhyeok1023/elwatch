# 0007. udica 기반 전용 SELinux 정책으로 컨테이너 실행

- Status: accepted
- Date: 2026-12-15

## Context

Rocky Linux 10.3(Enforcing)에서 기본 컨테이너 타입 `container_t`는 호스트 journal(`var_log_t`)을 읽지 못했다. 이 거부는 dontaudit 규칙 때문에 AVC로 남지 않았고, `label=disable`로 실행하면 읽혔다.

- `label=disable` 또는 `SecurityLabelDisable=true`: 컨테이너의 SELinux 격리를 없애므로 기각.
- journal을 `:z`/`:Z`로 재레이블: journald의 접근을 깨므로 기각.
- 컨테이너 없이 systemd 서비스로 실행: `unconfined_service_t`로 동작해 격리가 약해지므로 기각.

## Decision

udica로 생성한 전용 타입 `elwatch.process` 정책을 검토하고, 호스트에서 확인한 AVC 거부에 대한 최소 규칙(`var_log_t` 파일 map, 디렉터리 watch, `http_port_t` name_connect)만 추가해 `deploy/selinux/elwatch.cil`로 관리하며, quadlet은 `SecurityLabelType=elwatch.process`로 실행한다.

## Consequences

- journal 읽기와 Discord HTTPS 연결 외의 접근은 막힌 채로 Enforcing에서 동작한다.
- 배포 전에 관리자가 `semodule`로 정책을 적용해야 하고, udica의 `base_container` 템플릿이 필요하다.
- `http_port_t`에 묶인 다른 포트(80, 8443 등)로의 연결도 SELinux상 허용된다.
- 기능이나 접근 경로가 바뀌면 AVC를 확인하고 정책을 검토해 갱신해야 한다.
