# Fargate で GCP Workload Identity Federation (AWS) を使うときに「自前実装」が必要になりやすい理由（調査まとめ）

このドキュメントは、`cloud.google.com/go/auth v0.18.2` の実装をコードで追った結果をもとに、
**ECS/Fargate では WIF(AWS) で “勝手に認証してくれる” になりにくい理由**と、**自前実装の具体パターン**をまとめたものです。

---

## 前提：GCP WIF(AWS) の基本フロー（ライブラリがやること）

`type: "external_account"` かつ AWS 用の `subject_token_type`（`urn:ietf:params:aws:token-type:aws4_request`）の場合、概ね次の流れです。

1. **AWS “subject token” を生成**
   - AWS STS の `GetCallerIdentity` に対する **SigV4署名済みHTTPリクエスト**を作る
   - そのリクエスト（URL/method/headers）を JSON 化して URL-escape した文字列を `subject_token` として扱う
2. **GCP STS (`https://sts.googleapis.com/v1/token`) に token exchange**
   - `audience`, `subject_token`, `subject_token_type` を送って GCP 側の短命トークンを取得
3. （必要なら）**サービスアカウント Impersonation**
   - `service_account_impersonation_url` がある構成では IAMCredentials `generateAccessToken` を呼んで最終トークンを作る

このうち「1. subject token 生成」が **AWS のクレデンシャル取得とリージョン決定**に依存します。

---

## なぜ EC2 だと “動きやすい” のか

`cloud.google.com/go/auth v0.18.2` の AWS 実装（`aws1`）は、AWSの情報を次の2系統から取る前提です。

- **環境変数**
  - クレデンシャル：`AWS_ACCESS_KEY_ID` / `AWS_SECRET_ACCESS_KEY` / `AWS_SESSION_TOKEN`
  - リージョン：`AWS_REGION` or `AWS_DEFAULT_REGION`
- **EC2 IMDS (Instance Metadata Service)**
  - `http://169.254.169.254/latest/...`
  - IMDSv2 を使う場合は `imdsv2_session_token_url` で token を取って `X-aws-ec2-metadata-token` を付けて叩く

EC2ではこのIMDSが自然に使えるので、WIF構成（`environment_id: "aws1"`）のサンプル通りに動きやすいです。

---

## なぜ Fargate では “そのまま” だと動きにくいのか（自前が要る理由）

ECS/Fargate のタスクロール資格情報は通常 **EC2 IMDS (169.254.169.254)** ではなく、**ECS コンテナ資格情報エンドポイント**から取得します。

- 典型的には `AWS_CONTAINER_CREDENTIALS_RELATIVE_URI` / `AWS_CONTAINER_CREDENTIALS_FULL_URI` を使って
  コンテナ内から `169.254.170.2` 等へ HTTP で取りに行く方式（※ECSが環境変数でエンドポイントを教える）

ところが `cloud.google.com/go/auth v0.18.2` の AWS WIF 実装は、少なくとも以下の点で **ECS/Fargate の方式を直接サポートしていません**。

- **`AWS_CONTAINER_CREDENTIALS_*` を参照しない**
  - つまり「ECSの標準の資格情報配布方式」を自動で辿れない
- **`credential_source.url` を EC2 IMDS の “ロール名一覧→ロール名/でJSON” 形式として扱う**
  - Fargateのコンテナ資格情報エンドポイントのレスポンス形式と前提が合わない
- **リージョン決定も EC2 IMDS (`region_url`) 前提になりがち**
  - Fargateで `AWS_REGION` が必ず入っているとは限らない（タスク定義で明示していない等）

結果として、Fargate では **「AWSクレデンシャル＋リージョン」をライブラリが期待する形で供給する“橋渡し”**が必要になります。
これが「EC2と違って自前が要る」本質です。

---

## 自前実装の具体パターン（何をしないといけないか）

「FargateでWIFを使う」ための自前実装は、やることを分解すると次のどれかです。

### パターンA：`credential_source.executable` に寄せる（外部コマンドで subject token を生成）

**やること**
- Fargate上で動く小さなヘルパ（バイナリ or スクリプト）を用意し、
  - ECSのコンテナ資格情報エンドポイントからAWS一時クレデンシャルを取得
  - リージョンを決定（`AWS_REGION` を使う、なければECSメタデータ等）
  - SigV4署名した `GetCallerIdentity` リクエストを作る
  - ライブラリが期待する `subject_token` 文字列を出力
- WIF構成JSONの `credential_source` を `executable` 方式にする
  - 併せて **`GOOGLE_EXTERNAL_ACCOUNT_ALLOW_EXECUTABLES=1`** を設定（これが無いとライブラリが実行を拒否する）
  - 実行ファイルには `GOOGLE_EXTERNAL_ACCOUNT_AUDIENCE`（audience）と `GOOGLE_EXTERNAL_ACCOUNT_TOKEN_TYPE`（subject token type）が環境変数で渡される

**メリット**
- “ADC構成ファイルだけで完結” に近い（アプリ本体のコード改修を抑えられる）

**デメリット**
- ヘルパの配布/実行権限/監査が必要
 - `cloud.google.com/go/auth v0.18.2` の executable provider はレスポンスJSONの `token_type` を OIDC/SAML 系しか許容しないため、
   AWS `aws4_request` を返す場合は「`token_type` は jwt として扱い、`id_token` フィールドに “aws4_request の subject token 文字列” を入れる」
   という **実装上のトリック**が必要（ライブラリは中身を不透明な文字列として STS に渡すので成立する）

---

### パターンB：プログラムで `AwsSecurityCredentialsProvider` を差し込む（AWS SDKに任せて自動更新）

`cloud.google.com/go/auth/credentials/externalaccount` は `AwsSecurityCredentialsProvider` を受け取れるため、
アプリ側が provider を実装し、**ECSの標準チェーン（AWS SDK）から都度クレデンシャルを取得**させる方法です。

**やること**
- AWS SDK v2 の default credential chain を使って
  - `AwsRegion()` を返す
  - `AwsSecurityCredentials()`（AccessKey/Secret/SessionToken）を返す
- それを `externalaccount.NewCredentials(...)` に渡し、作った `*auth.Credentials` をクライアントに設定

**メリット**
- AWS SDK が期限前にクレデンシャルを取り直すため、環境変数固定のように「期限切れで必ず詰む」を避けられる（ただし取得先の一時障害などで失敗は起こり得る）
- 追加バイナリ不要

**デメリット**
- アプリ側の実装が増える（ただし“橋渡し”だけ）
- WIF JSON のパース（audience等）や設定の注入をアプリ側で扱う必要が出ることがある

---

### パターンC：ECSクレデンシャルを環境変数に注入する（ただし “更新” が必須）

**注意：1回だけ注入はダメです。**
ECS/Fargateの一時クレデンシャルは期限があるため、起動時に1回だけ
`AWS_ACCESS_KEY_ID` 等に固定すると **いずれ切れて失敗**します。

**やること（このパターンを取るなら必須）**
- 次のどちらかで **更新し続ける**仕組みが必要
  - アプリ内で定期リフレッシュ（期限を見て更新）
  - もしくはサイドカー/エントリポイントで定期的に取り直してプロセスに反映（ただし“プロセス環境変数の更新”は扱いが難しい）

**メリット**
- 既存の `environment_id: aws1` 実装に寄せられる

**デメリット**
- 更新を正しく作るのが意外と面倒（失敗時の挙動、競合、反映方法など）

---

## 代替案：WIFをやめてサービスアカウント鍵にする（実装最小だが鍵の運用が必要）

「とにかく実装を増やしたくない/まず安定稼働させたい」なら、WIFではなくサービスアカウント鍵JSONでADCに寄せるのが手堅いです。

ただし `GOOGLE_APPLICATION_CREDENTIALS` は **パス**なので、ファイル化が面倒な場合は次のような実装が現実的です。

- SSM Parameter Store から注入した JSON を **環境変数**（例：`GCP_SA_KEY_JSON`）に入れる
- アプリがそれを **メモリ上で `credentials.NewCredentialsFromJSON(credentials.ServiceAccount, ...)`** に渡す

（このリポジトリの現状はこの方式にも対応しています）

---

## まとめ（判断基準）

- **セキュリティ最優先**（鍵を持たない）なら：WIF
  - ただし `cloud.google.com/go/auth v0.18.2` の範囲では、Fargateは橋渡しが必要になりがち
  - 現実的には **パターンA or B** が有力
- **実装最小・安定稼働優先**なら：サービスアカウント鍵
  - ただし鍵管理（SSM/Secrets/ローテ等）の運用は必要

