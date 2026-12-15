# Architecture Decision Records

되돌리기 어려운 설계 결정과 그 이유를 기록한다. 형식은 Michael Nygard의 ADR을 따른다.

## 작성 대상

다음 중 하나에 해당할 때만 쓴다.

- 나중에 바꾸는 비용이 큰 결정 (알림 채널, 이벤트 수집 방식, 상태 저장 방식 등)
- 보안 또는 SELinux 동작에 영향을 주는 결정 (실행 권한, 비밀 값 주입, 정책 모듈 등)
- 합리적인 대안이 있었고 나중에 다시 논의될 가능성이 있는 결정

코드와 커밋 메시지로 충분한 선택, 쉽게 되돌릴 수 있는 선택은 쓰지 않는다.

## 파일

- 경로: `docs/adr/NNNN-title-with-dashes.md`
- 번호는 `0001`부터 순서대로 붙이고 재사용하지 않는다.
- 제목은 영문 소문자와 하이픈으로 쓴다.
- 결정 하나에 파일 하나.
- 템플릿 파일은 두지 않는다. 아래 골격을 그대로 쓴다.

## 골격

```md
# NNNN. 제목

- Status: proposed
- Date: YYYY-MM-DD

## Context

## Decision

## Consequences
```

섹션은 이 세 개뿐이다. 다른 섹션을 추가하지 않는다.

- **Context**: 문제, 제약, 검토한 대안을 사실만 가치중립적으로 쓴다. 대안은 하나당 한 줄로, 기각 이유를 함께 적는다.
- **Decision**: 결정을 "~한다" 형태의 완전한 문장으로 쓴다. 결정 하나만 쓴다.
- **Consequences**: 알려진 이점과 단점을 모두 쓴다. 후속 작업이 있으면 함께 쓴다.

분량은 한 페이지 이내로 한다.

## Status

`proposed`, `accepted`, `rejected`, `deprecated`, `superseded by NNNN` 중 하나.

사용자가 결정하기 전까지는 `proposed`로 두고, Decision에는 아무것도 쓰지 않는다.

## 수정 규칙

- `accepted` 이후에는 본문을 고치지 않는다. 오타 수정만 허용한다.
- 결정이 바뀌면 새 ADR을 쓰고, 이전 ADR은 Status만 `superseded by NNNN`으로 바꾼다.

## 쓰지 않는 것

- 기술 일반 설명, 튜토리얼
- 코드, 설정 전문 (코드 저장소에 둔다)
- 사용자가 결정하지 않은 내용, 실제로 하지 않은 검토나 지어낸 근거
