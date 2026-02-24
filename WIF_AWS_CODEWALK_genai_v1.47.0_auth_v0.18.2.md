# AWS → GCP (Workload Identity Federation) コードウォーク資料  
（`google.golang.org/genai v1.47.0` + `cloud.google.com/go/auth v0.18.2` 前提）

この文書は、AWS のアイデンティティ（SigV4署名 GetCallerIdentity）を **GCP STS で token exchange**して、最終的に Vertex AI などの GCP API を叩ける **GCP Access Token**（必要に応じて SA impersonation 後のトークン）を得るまでを、**ソースコードの場所（GitHub URL）と実行順**に沿って説明します。

---

## 前提（バージョン）

このリポジトリの `go.mod` は以下を直接依存として持ちます。

- `google.golang.org/genai v1.47.0`
- `cloud.google.com/go/auth v0.18.2`

（確認: `go.mod`）

---

## 前提（external_account AWS 設定の例）

質問で扱っている JSON は概ね次の形です（`environment_id: aws1` + `subject_token_type: aws4_request`）。

```json
{
  "type": "external_account",
  "audience": "//iam.googleapis.com/projects/.../workloadIdentityPools/.../providers/...",
  "subject_token_type": "urn:ietf:params:aws:token-type:aws4_request",
  "service_account_impersonation_url": "https://iamcredentials.googleapis.com/v1/projects/-/serviceAccounts/...:generateAccessToken",
  "token_url": "https://sts.googleapis.com/v1/token",
  "credential_source": {
    "environment_id": "aws1",
    "region_url": "http://169.254.169.254/latest/meta-data/placement/availability-zone",
    "url": "http://169.254.169.254/latest/meta-data/iam/security-credentials",
    "regional_cred_verification_url": "https://sts.{region}.amazonaws.com?Action=GetCallerIdentity&Version=2011-06-15"
  }
}
```

---

## リポジトリURL（参照先）

### genai
- リポジトリ: `googleapis/go-genai`
- 想定タグ: `v1.47.0`

### auth
- リポジトリ: `googleapis/google-cloud-go`
- 想定タグ: `auth/v0.18.2`（google-cloud-go はサブモジュール毎に `auth/vX.Y.Z` のタグが切られる運用です）

以降のリンクはこの想定に基づきます（もしタグ名が違う場合でも、ローカルの該当ファイル/行はこの文書内に書かれているので追えます）。

---

## 実行順の全体像（どこで「GCPの権限」を得るか）

結論として、AWS から GCP リソースへアクセスできる権限（= **GCP Access Token**）を得る瞬間は次の2段です。

- **(A) GCP STS の token exchange が成功して `access_token` を受け取った時点**
- **(B) `service_account_impersonation_url` が設定されている場合は、その後 IAMCredentials `generateAccessToken` が成功して SA としての `accessToken` を受け取った時点**

これを「コードの呼び出し順」に落とすと次章の通りです。

---

## 1. genai が ADC を拾う（`DetectDefault` が呼ばれる場所）

Vertex AI backend で **明示的に `ClientConfig.Credentials` を渡していない**場合、`genai.NewClient` が ADC を探します。

- `genai.NewClient` 内で ADC を拾う箇所:
  - [`client.go#L278-L286`](https://github.com/googleapis/go-genai/blob/v1.47.0/client.go#L278-L286)

ここで `credentials.DetectDefault(...)`（= `cloud.google.com/go/auth/credentials.DetectDefault`）が呼ばれ、以降は auth 側に制御が移ります。

---

## 2. auth が `GOOGLE_APPLICATION_CREDENTIALS` の external_account JSON を読む

`credentials.DetectDefault` は、次の優先順で ADC を探します。

- `GOOGLE_APPLICATION_CREDENTIALS` があればそれを読む
- well-known file（gcloud の `application_default_credentials.json`）
- GCE なら metadata から取る

該当箇所:
- [`auth/credentials/detect.go#L141-L166`](https://github.com/googleapis/google-cloud-go/blob/auth/v0.18.2/auth/credentials/detect.go#L141-L166)

この段階では「ファイルを読んで `*auth.Credentials` を作る準備」をしているだけで、まだ token exchange は起きません。

---

## 3. `type: external_account` 判定 → `handleExternalAccount` に分岐

読み込んだ JSON は `fileCredentials` に渡され、`type` を見て分岐します。

external_account へ入る分岐:
- [`auth/credentials/filetypes.go#L33-L76`](https://github.com/googleapis/google-cloud-go/blob/auth/v0.18.2/auth/credentials/filetypes.go#L33-L76)

`handleExternalAccount` 本体:
- [`auth/credentials/filetypes.go#L189-L242`](https://github.com/googleapis/google-cloud-go/blob/auth/v0.18.2/auth/credentials/filetypes.go#L189-L242)

ここで `f.ClientID` / `f.ClientSecret` が使われているように見えますが、**この時点で既に JSON パース済み**です（次節参照）。

---

## 4. `ClientID` / `ClientSecret` は「JSONを Unmarshal した結果」として入る

external_account の構造体定義（`client_id` / `client_secret` が JSON のフィールドとして定義されている）:
- [`auth/internal/credsfile/filetype.go#L60-L75`](https://github.com/googleapis/google-cloud-go/blob/auth/v0.18.2/auth/internal/credsfile/filetype.go#L60-L75)

パース処理（単に `json.Unmarshal`）:
- [`auth/internal/credsfile/parse.go#L49-L56`](https://github.com/googleapis/google-cloud-go/blob/auth/v0.18.2/auth/internal/credsfile/parse.go#L49-L56)

つまり `client_id` / `client_secret` は「**設定 JSON に書かれていれば**」この時点で `f` に入ります。書かれていなければ空文字のままです。

---

## 5. external_account token provider が組み立てられる（ここからが WIF 本体）

`handleExternalAccount` は internal externalaccount の TokenProvider を作ります。

- `NewTokenProvider`（impersonation の有無で分岐しつつ、最終的な `TokenProvider` を返す）:
  - [`auth/credentials/internal/externalaccount/externalaccount.go#L227-L272`](https://github.com/googleapis/google-cloud-go/blob/auth/v0.18.2/auth/credentials/internal/externalaccount/externalaccount.go#L227-L272)

ここで `service_account_impersonation_url` がある場合、内部的には

- まず STS exchange 用の `tokenProvider` を作り
- それをソースとして `impersonate.NewTokenProvider(...)` をラップする

という構成になります。

---

## 6. AWS subject token を作る（SigV4署名 GetCallerIdentity）

`environment_id: "aws1"` の場合、`newSubjectTokenProvider` が AWS 用 provider を選びます。

- `environment_id` を見て AWS provider を選ぶ箇所:
  - [`auth/credentials/internal/externalaccount/externalaccount.go#L342-L376`](https://github.com/googleapis/google-cloud-go/blob/auth/v0.18.2/auth/credentials/internal/externalaccount/externalaccount.go#L342-L376)

この AWS provider が呼ばれるのは、external_account のトークン取得処理（`tokenProvider.Token()`）の冒頭で **`tp.stp.subjectToken(ctx)` が呼ばれるタイミング**です。

- `subject_token` を要求（呼び出し）している箇所:
  - [`auth/credentials/internal/externalaccount/externalaccount.go#L287-L291`](https://github.com/googleapis/google-cloud-go/blob/auth/v0.18.2/auth/credentials/internal/externalaccount/externalaccount.go#L287-L291)

では `tokenProvider.Token()` は誰が呼ぶのか？というと、**`genai` が発行する API リクエストの送信（HTTP RoundTrip）時**です。
（Vertex AI / API Key なしの経路では `httptransport.NewClient` を使い、Transport が毎リクエスト `creds.Token(ctx)` を呼びます）

- `genai` が `httptransport.NewClient` に `Credentials` を渡して HTTP client を作る箇所:
  - [`google.golang.org/genai/client.go#L315-L324`](https://github.com/googleapis/go-genai/blob/v1.47.0/client.go#L315-L324)
- `httptransport` の Transport がリクエスト毎に `t.creds.Token(req.Context())` を呼ぶ箇所:
  - [`auth/httptransport/transport.go#L209-L235`](https://github.com/googleapis/google-cloud-go/blob/auth/v0.18.2/auth/httptransport/transport.go#L209-L235)
- `auth.Credentials` は `TokenProvider` を埋め込んでいるため、`creds.Token(ctx)` は内部の `TokenProvider.Token(ctx)` に委譲される:
  - [`auth/auth.go#L139-L151`](https://github.com/googleapis/google-cloud-go/blob/auth/v0.18.2/auth/auth.go#L139-L151)

AWS provider が `subject_token` を作る箇所（重要）:
- [`auth/credentials/internal/externalaccount/aws_provider.go#L95-L178`](https://github.com/googleapis/google-cloud-go/blob/auth/v0.18.2/auth/credentials/internal/externalaccount/aws_provider.go#L95-L178)

ここでやっていること（要点）:

- `credential_source.url` / `region_url` などから **AWSのリージョンと一時クレデンシャル**を取得
- `regional_cred_verification_url`（`https://sts.{region}.amazonaws.com?...GetCallerIdentity...`）への **SigV4署名済みHTTPリクエスト**を作る
- そのリクエスト（URL/method/headers）を JSON 化して `url.QueryEscape()` した文字列を **subject_token** として返す

> この時点ではまだ GCP のトークンはありません。あくまで「AWS側の身分証明（subject_token）の材料」ができた段階です。

---

## 7. GCP STS へ token exchange（ここで初めて GCP の Access Token を得る）

token provider が `Token()` を呼ばれると、まず `subjectToken()` を取り、それを GCP STS に投げます。

- STS exchange を実行する箇所:
  - [`auth/credentials/internal/externalaccount/externalaccount.go#L287-L339`](https://github.com/googleapis/google-cloud-go/blob/auth/v0.18.2/auth/credentials/internal/externalaccount/externalaccount.go#L287-L339)

`ExchangeToken` が form で送っている中身:
- [`auth/credentials/internal/stsexchange/sts_exchange.go#L64-L115`](https://github.com/googleapis/google-cloud-go/blob/auth/v0.18.2/auth/credentials/internal/stsexchange/sts_exchange.go#L64-L115)

この `ExchangeToken` が成功し、レスポンスの `access_token` を `auth.Token` にして返した時点が、
**AWS → GCP で “GCPの権限（Access Token）を得た瞬間”**です。

---

## 8. （設定がある場合）サービスアカウント Impersonation（最終トークン）

`service_account_impersonation_url` がある場合は、STSで得たトークンを `Authorization: Bearer ...` に載せて
IAMCredentials `generateAccessToken` を呼びます。

- impersonation のHTTP呼び出し（`POST ...:generateAccessToken`）:
  - [`auth/credentials/internal/impersonate/impersonate.go#L102-L152`](https://github.com/googleapis/google-cloud-go/blob/auth/v0.18.2/auth/credentials/internal/impersonate/impersonate.go#L102-L152)

この呼び出しが成功し `accessToken` を受け取った時点で、以降の GCP API 呼び出しは **サービスアカウント権限**で行われます。

---

## 付録：Fargate（ECS）で詰まりやすいポイント（このコード順のどこか）

上の手順のうち、Fargate で “そのまま” 動きにくいのは主に **ステップ6（AWSリージョン/クレデンシャルの取り方）**です。

- `environment_id: aws1` 実装は **EC2 IMDS (`169.254.169.254`) 前提**のURLを `credential_source` に持つことが多い
- ECS/Fargate では通常 **コンテナ資格情報エンドポイント**（`AWS_CONTAINER_CREDENTIALS_*`）が主で、形式が違う

この差分については `WIF_FARGATE.md` に整理済みです。

