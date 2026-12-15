# 0004. rootful quadlet에서 컨테이너 내부 비root 유저로 실행

- Status: accepted
- Date: 2026-12-15

## Context

호스트 journal을 읽으려면 root 또는 systemd-journal 그룹 권한이 필요하다. 배포는 podman quadlet이다.

- rootless quadlet: user namespace 매핑 때문에 호스트 systemd-journal 그룹 권한 유지 여부를 별도로 확인해야 해서 1순위에서 제외.
- 컨테이너 root 실행: 필요 이상의 권한이라 기각.

## Decision

`/etc/containers/systemd`의 rootful quadlet으로 실행하되, 컨테이너 프로세스는 `User=`로 비root UID, `GroupAdd=`로 호스트 systemd-journal GID만 부여하고 모든 capability를 제거하며 호스트 마운트는 전부 읽기 전용으로 한다.

## Consequences

- journal 읽기에 필요한 그룹 권한만 가진다.
- 호스트 systemd-journal GID를 배포 시 확인해 설정해야 한다.
- 이 구성이 Rocky 10에서 동작하지 않으면 원인을 보고하고 새 ADR로 변경한다.
