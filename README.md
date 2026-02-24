# translator
 translator

## 認証（Vertex AI）

このCLIは `google.golang.org/genai` を使い、Vertex AI 用に認証が必要です。

- **推奨（ファイル不要）**: `GCP_SA_KEY_JSON`（サービスアカウント鍵JSON）を環境変数で渡す
  - ECS/Fargate なら SSM Parameter Store / Secrets Manager から環境変数へ注入して使えます
- **代替**: `GCP_SA_KEY_JSON_B64`（上記JSONをbase64したもの）
- **それ以外**: 何も指定しなければ ADC（`GOOGLE_APPLICATION_CREDENTIALS` など）にフォールバックします

## Docker で ADC（`gcloud auth application-default login`）を使う場合の注意

このイメージは `distroless:nonroot` で実行されるため、ホストの `~/.config/gcloud/application_default_credentials.json` は
そのままマウントすると **権限(0600)の都合で読めない** ことがあります。

ローカルで手早く動かす例（ホストの UID/GID で実行し、ADC ファイルを明示指定）:

```bash
docker run --rm \
  --user "$(id -u):$(id -g)" \
  -e GOOGLE_CLOUD_PROJECT=YOUR_PROJECT_ID \
  -e GOOGLE_CLOUD_LOCATION=asia-northeast1 \
  -e GOOGLE_APPLICATION_CREDENTIALS=/tmp/adc.json \
  -v ~/.config/gcloud/application_default_credentials.json:/tmp/adc.json:ro \
  translator -p "テスト"
```
