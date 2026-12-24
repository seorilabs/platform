# Cloud Run 비밀값

서버는 부팅할 때 비공개 버킷 `seorilabs-platform-runtime-secrets`에서 비밀값을 읽는다. 어떤 서버가 무엇을 읽는지는 `runtime-secrets.json`이 원본이다. 설계는 [runtime-secret-files](../../docs/design/2026-12-24-runtime-secret-files/design.md)에 있다.

## 값 바꾸기

원본은 자격증명 보관함(`~/.config/seorilabs`)이다. 보관함을 먼저 고치고 백업한 뒤 올린다.

```bash
gcloud storage cp --content-type=application/octet-stream <원본 파일> \
  gs://seorilabs-platform-runtime-secrets/<비밀이름>/current
```

현재 값을 받아 고쳐야 하면(예: `iap-catalog` 병합) 화면에 출력하지 않고 본인만 읽는 파일로 받는다.

```bash
(umask 077; gcloud storage cp gs://seorilabs-platform-runtime-secrets/<비밀이름>/current <임시 파일>)
```

떠 있는 서버는 예전 값을 계속 쓴다. 바로 반영하려면 그 비밀값을 쓰는 서버의 새 리비전을 만든다. 이전 값 5개는 버킷의 객체 버전으로 남는다.

## 비밀값 추가하기

1. `<비밀이름>/` 관리 폴더를 만들고, 읽을 서비스 계정에만 `roles/storage.objectViewer`를 준다. 버킷 전체 권한으로 주지 않는다.
2. 값을 올린다.
3. `runtime-secrets.json`에 서버와 환경변수 이름을 적고, `scripts/runtime_secrets_test.py`의 허용 목록도 고친다.
4. PR을 합친다. 배포가 끝나면 workflow가 실제 설정을 목록과 대조한다.

```bash
gcloud storage managed-folders create gs://seorilabs-platform-runtime-secrets/<비밀이름>/
gcloud storage managed-folders add-iam-policy-binding gs://seorilabs-platform-runtime-secrets/<비밀이름>/ \
  --member=serviceAccount:<서비스 계정> --role=roles/storage.objectViewer
```
