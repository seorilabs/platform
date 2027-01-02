# 소금과 나침반 인장 구매의 결제 알림 누락 수정

소금과 나침반의 소모성 상품 4종(`saltcompass_seal_s`, `saltcompass_seal_m`, `saltcompass_seal_l`, `saltcompass_starter`)은 `grantSaltPurchase`에서 지급한다. 이 함수는 `iap.granted`를 기록하지 않아 지급이 끝나도 Slack `#결제알림`에 아무것도 오지 않는다. 2026-11-28 Google Play 실결제 1건은 지급 원장에 있지만 Backoffice 수신 기록에는 없다. 같은 앱의 영구 상품 `saltcompass_charter`는 공통 지급 경로를 쓰므로 알림이 정상으로 나갔다.

인장 지급이 실제로 적용될 때 같은 Firestore transaction에 기존 `iap.granted` 이벤트를 저장한다. 이후 전송은 기존 발신 대기열과 Backoffice 경로를 그대로 쓴다. 속성은 다른 지급 경로와 같이 `platform`, `entitlementId`, `platformUserId`, `grantKind`이며, 마켓이 확인한 경우에만 `isTestPurchase`와 국가를 더한다. 국가는 다른 지급 경로처럼 주문 문서에도 남긴다.

- 같은 주문의 재시도와 복원, 보류된 구매, 다른 계정의 주문, 환불과 환불 뒤 재검증은 지급 알림을 만들지 않는다.
- 같은 상품을 다시 사면 주문마다 한 번씩 알린다.
- 알림 저장이 실패하면 인장과 주문 기록도 함께 롤백하고 재시도로 전체를 처리한다.

상품, 가격, 지급량, API 계약과 앱은 바꾸지 않는다. 과거에 누락된 알림은 다시 보내지 않는다. Backoffice는 이미 이 이벤트를 받으므로 바꿀 것이 없다.

검증은 L1 개발 환경이다. Firestore 에뮬레이터에서 상품, 마켓, 테스트 여부, 재시도, 동시 요청, 재구매, 환불, 보류, 롤백을 확인하고 서비스 전체 회귀를 실행한다. 화면과 기기 검수는 해당하지 않는다. 운영 구매나 합성 메시지는 만들지 않으며, 배포 뒤 실제 수신은 다음 인장 구매에서 확인한다.

승인: 사용자가 2027-01-02 대화에서 원인과 수정 방법을 확인하고 PR, 병합, 운영 서버 배포까지 지시했다. Version Impact: patch.
