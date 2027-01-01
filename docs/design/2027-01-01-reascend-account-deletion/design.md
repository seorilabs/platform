# reascend 계정 삭제를 공통 삭제 작업으로 합친다

2027-01-01 사용자가 reascend에만 계정 삭제 배치가 따로 있는 이유를 묻고, 공통 서버로 옮겨 배포한 뒤 정상 동작을 확인하고 전용 배치와 비밀값 3개를 삭제하는 것까지 승인했다.

reascend는 공통 계정 삭제가 생기기 전에 자체 삭제 절차를 만들었다. 지금은 앱이 두 서버에 각각 접수하고, 두 서버가 각자 배치를 돌려 지운다. 다른 앱은 공통 서버의 `platform-worker` 하나가 앱 데이터까지 지운다.

## 동작

공통 삭제 작업이 reascend 프로젝트에서 Firebase 계정을 지우기 전에 다음을 차례로 한다. 접수 직후와 4일 뒤 마지막 단계에서 두 번 실행하며, 몇 번을 실행해도 결과가 같다.

1. `accountDeletions/{uid}`에 만료 시각(`expireAt`, 35일 뒤)을 적는다. 이 문서가 있으면 reascend Functions가 그 계정의 저장을 거절한다.
2. `players/{uid}`와 `testPlayers/{uid}` 아래 문서를 모두 지운다.
3. 모든 순위표의 `entries` 가운데 `playerId`가 같은 기록을 지운다.
4. 구매 기록(`iapTransactions`, `testIapTransactions`)은 환불 대조에 필요해 남기고, `playerId`만 무작위 `deleted:` 값으로 바꾼다.
5. 앞 단계가 모두 성공했을 때만 Firebase 계정을 지운다. 하나라도 실패하면 기존 재시도가 처음부터 다시 한다.

BigQuery 사본 삭제에는 reascend의 옛 이벤트를 찾는 조건을 더한다. 2026-09-26까지 게임 서버가 대신 보낸 이벤트에는 `user_id`가 없고 `user_pseudo_id`가 uid의 SHA-256 앞 128비트다. 운영 표에 266행이 남아 있고, 이 식별자를 가진 계정 22개는 모두 공통 계정이 있다. 같은 이벤트의 Google Analytics 쪽 원본은 보관 기간 2개월이 지났다.

API, 접수증, 작업 단계와 주기는 바뀌지 않는다.

## 권한

`platform-auth@reascend`에 `roles/datastore.user`를 준다. `my-little-parasite`와 `starter-game`의 같은 계정이 이미 쓰는 권한이다. 배포보다 먼저 주어야 삭제 작업이 권한 오류로 멈추지 않는다.

순위표를 찾는 질의에는 `entries.playerId`의 컬렉션 그룹 색인이 필요하다. reascend의 `firestore.indexes.json`에 있고, 2027-01-01 운영에서 `READY`인 것을 확인했다. 에뮬레이터는 색인이 없어도 통과하므로 이 색인을 지우면 안 된다.

## 순서

1. 권한을 준다.
2. 이 저장소를 배포한다. 이때 reascend의 기존 배치도 함께 돌지만, 두 쪽 모두 같은 데이터를 멱등하게 지우므로 충돌하지 않는다.
3. reascend Functions를 배포한다. 접수와 상태 조회를 공통 서버에 넘기고 `accountDeletions/{uid}`로 저장을 막는다.
4. 시험 계정으로 운영 삭제를 확인한 뒤 reascend의 배치, 계정 삭제 트리거, 비밀값 3개를 삭제한다.

되돌릴 때는 3을 이전 배포로, 2를 이전 이미지로 돌린다. 4를 마친 뒤에는 reascend의 이전 버전을 다시 배포할 수 없다.

## 인수조건

- AC1 대상 계정의 게임 문서와 순위가 0건이 되고, 다른 계정의 문서는 그대로다.
- AC2 구매 기록은 남고 소유자만 `deleted:` 값으로 바뀐다.
- AC3 저장 차단 문서가 가장 먼저, Firebase 계정 삭제가 가장 나중이다. 중간 실패 때 계정을 지우지 않는다.
- AC4 저장 차단 문서는 마지막 단계 뒤에도 30일 넘게 남는다.
- AC5 옛 서버 중계 이벤트가 reascend 계정에 한해 삭제 대상에 든다.

AC1, AC2, AC4는 Firestore 에뮬레이터에서, AC3과 AC5는 단위 시험으로 확인한다. AC5의 SQL은 운영 BigQuery의 실행 없는 문법 검사도 통과해야 한다. 기기 검수는 없다.
