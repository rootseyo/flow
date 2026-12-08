# BrightFlow

**Jira와 팀의 도구를 위한 워크플로 자동화**

BrightFlow는 BrightNetworks의 워크플로 자동화 서비스로, https://app.brightnetworks.kr 에서 SaaS로 운영합니다. Google 계정이나 이메일로 가입하면 자신의 워크스페이스가 만들어집니다. 애플리케이션과 PostgreSQL 두 컨테이너로 동작하고, 외부 시스템과는 Outbound HTTPS만으로 연결합니다.

현재 제공하는 기능:

- 초안, 변경 불가능한 게시 버전, CEL 조건·변환, 실시간 실행 진행 표시를 갖춘 시각적 워크플로 편집기
- 버전에 고정된 실행과 노드 단위 기록으로, 워커가 재시작돼도 완료한 단계를 다시 실행하지 않는 실행 엔진
- 서비스 계정 OAuth 2.0 Client Credentials 기반 Jira Cloud 연결, 연결 상태와 API 사용량 추적
- Confluence Cloud(페이지 생성, 댓글), Gmail(메일 보내기, 선택 기능) 연결. Confluence는 실제 환경 검증 전입니다(ADR 0016). Atlassian 제품은 Cloud만 연결합니다. 새 Jira Data Center 연결은 만들 수 없고, 기존 연결은 그대로 동작합니다(ADR 0022).
- Workflow 템플릿과 시작 화면: Jira Cloud, Confluence, Gmail, 스케줄, 수동 실행에서 시작
- Polling 엔진: Jira Polling 트리거가 JQL 범위에서 이슈 생성·변경·상태 전환을 감지합니다. Inbound 포트가 필요 없습니다. 같은 연결과 범위를 쓰는 워크플로는 Polling 스트림 하나를 공유합니다. 이벤트는 정규화·중복 제거되며 이벤트 하나가 같은 워크플로를 두 번 실행하지 않습니다.
- 결과가 불확실한 쓰기를 확인 없이 반복하지 않는 Jira 작업 단계(이슈 수정·상태 전환·댓글)와 루프 방지, cron 스케줄 트리거

Webhook·Hybrid 이벤트 모드, 이슈 생성, 추가 커넥터는 계획 단계입니다(IMPLEMENTATION_PLAN.md). 고객 Jira 사이트를 연결하기 전에 [Atlassian 컴플라이언스 체크리스트](docs/compliance/atlassian.md)를 확인하세요.

저장소는 비공개입니다: [BrightNetworks-kr/B-Flow](https://github.com/BrightNetworks-kr/B-Flow)

## 로컬 설치

Docker와 Compose 플러그인이 설치된 환경에서 실행합니다.

```sh
docker compose up -d --build
docker compose ps
```

로컬에서 쓸 계정을 만든 뒤 http://localhost:8080 에서 로그인합니다. 화면 상단에서 한국어를 선택할 수 있습니다.

```sh
echo '12자-이상의-비밀번호' | docker compose exec -T -e BRIGHTFLOW_NEW_EMAIL=me@example.com -e BRIGHTFLOW_NEW_WORKSPACE=Dev brightflow /brightflow create-account
```

이메일 인증·비밀번호 재설정·Google 로그인을 통한 가입에는 `BRIGHTFLOW_PUBLIC_URL`, 약관·개인정보 처리방침 URL과 버전, SMTP 또는 Google 설정이 필요합니다(.env.example, ADR 0015).

PostgreSQL 포트는 외부에 공개하지 않습니다. 관리 화면은 기본적으로 호스트 루프백에서만 접속할 수 있습니다. HTTPS 리버스 프록시를 구성할 때 BRIGHTFLOW_SECURE_COOKIE=true를 설정하세요. 데이터와 자동 생성된 DB 비밀번호는 각각 database와 credentials 볼륨에 저장합니다. 이전하거나 복구할 때는 두 볼륨을 함께 보관하세요.

## 개발 및 검증

`make build`로 UI가 내장된 실행 파일을 생성합니다. `make lint test`로 Go 및 프런트엔드를 검사합니다. PostgreSQL을 설치한 뒤 `make integration PG_BIN="$(pg_config --bindir)" BROWSER_CHANNEL=chrome`으로 임시 DB와 설치된 Chrome을 사용한 통합 테스트를 실행할 수 있습니다.

단계별 구현과 검증 현황은 TASKS.md에서 확인할 수 있습니다.

Jira Cloud 연결 설정과 지원되는 API는 [Jira 커넥터 가이드](docs/connectors/jira.md)에서 확인할 수 있습니다.

## 라이선스

BrightFlow는 BrightNetworks의 독점 소프트웨어이며 소스 코드는 배포 라이선스가 부여되지 않습니다. 배포 이미지의 개인 및 기업 내부 업무용 무료 사용을 목표로 하며, 관련 조건은 법률 검토 중입니다(LICENSE 참고). 서드파티 구성 요소는 각자의 라이선스를 따릅니다(NOTICE, THIRD_PARTY_LICENSES.txt).
