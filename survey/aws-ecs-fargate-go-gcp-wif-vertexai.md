# AWS ECS Fargate（Go）から GCP（主に Vertex AI）へ Workload Identity Federation（AWS→GCP）で認証アクセスする実践事例まとめ

作成日: 2026-02-23

## ねらい

AWS ECS Fargate 上で動く **Go** のタスクから、GCP のリソース（特に **Vertex AI / Gemini**）へアクセスする際に、**サービスアカウントキー（JSON鍵）を持たず**に **Workload Identity Federation (WIF)** を使って認証するための、実践事例（記事）と実装パターンを整理します。

このリポジトリには、Fargateで詰まりやすい点の調査（`WIF_FARGATE.md`）と、Goでの実装（`main.go`）が既に含まれています。

---

## 結論（重要ポイントだけ）

- **Fargateの詰まりどころ**: GCP側ライブラリのAWS実装は、しばしば **EC2 IMDS (`169.254.169.254`) 前提**の例に寄っているため、ECS/Fargateの **コンテナ資格情報エンドポイント**（`AWS_CONTAINER_CREDENTIALS_*`）との差分で詰まりやすい。
- **推奨パターン（本リポジトリ採用）**: Goアプリ側で **AWS SDK v2 の default credential chain** を使って ECS/Fargate の一時クレデンシャルを取得し、`cloud.google.com/go/auth/credentials/externalaccount` に **`AwsSecurityCredentialsProvider`** として橋渡しする（期限更新もAWS SDKが面倒を見る）。
- **Vertex AI**: 上記で得た `*auth.Credentials` を `google.golang.org/genai` の `ClientConfig.Credentials` に渡せば、Vertex AI API 呼び出し時に自動で STS exchange →（必要なら）SA impersonation が走る。

---

## 本リポジトリでのGo実装（Fargate向け：パターンB）

- 実装: `main.go`
  - `GCP_WIF_AUDIENCE` がある場合、`externalaccount.NewCredentials(...)` を構築
  - AWS側は `aws-sdk-go-v2` の `LoadDefaultConfig` を使い、ECS/Fargateで標準の `AWS_CONTAINER_CREDENTIALS_*` を辿れる
  - リージョンは `AWS_REGION` を要求（タスク定義で明示する想定）
- 解説: `WIF_FARGATE.md`（なぜFargateで詰まりやすいか／実装パターンA/B/C）
- コードウォーク: `WIF_AWS_CODEWALK_genai_v1.47.0_auth_v0.18.2.md`（STS exchangeやimpersonationまでの呼び出し順が追える）

---

## 実践事例（記事）

### Vertex AI（Gemini）寄り

- **Amazon EC2からWorkload Identity連携を使用して、Google CloudのVertex AIのGeminiをセキュアに呼び出す | DevelopersIO**
  - `https://dev.classmethod.jp/articles/aws-ec2-to-vertex-ai-gemini-workload-identity/`
  - EC2事例だが、**GCP側（Pool/Provider/属性マッピング/条件/必要API）**の設定が具体的で、ECS/Fargateへ横展開する際の土台になる

### ECS/Fargate（コンテナ）寄り（GCPサービスはBigQuery等だが、WIF部分はVertex AIにも共通）

- **FargateでWorkload Identity連携を使う一番良い方法 | DevelopersIO**
  - `https://dev.classmethod.jp/articles/best-way-to-use-fargate-workload-identity/`
  - Fargateの資格情報取得・更新（ローテーション）や、コンテナ環境差分の吸収パターンが具体的

- **AWSコンテナ環境からGoogle CloudへWorkload Identity Federationで接続する | Zenn**
  - `https://zenn.dev/nextbeat/articles/aws-container-workload-identity`
  - App Runner / ECS / Fargate などコンテナ環境を横断する実装パターン（言語はNode中心だが考え方は共通）

- **ECS/Fargateからサービスアカウントキーを使わずにGoogle CloudのAPIにアクセスする方法 - Yappli Tech Blog**
  - `https://tech.yappli.io/entry/2023/01/10/ECS/Fargate%E3%81%8B%E3%82%89%E3%82%B5%E3%83%BC%E3%83%93%E3%82%B9%E3%82%A2%E3%82%AB%E3%82%A6%E3%83%B3%E3%83%88%E3%82%AD%E3%83%BC%E3%82%92%E4%BD%BF%E3%82%8F%E3%81%9A%E3%81%ABGoogle_Cloud%E3%81%AEAPI%E3%81%AB`
  - Confused Deputy 対策や、属性条件による制御など **セキュリティ設計**の観点が強い

- **ECSからGCPの通信でWorkload Identityを導入して、GCPのサービスアカウントキーを撲滅した - Adwaysエンジニアブログ**
  - `https://blog.engineer.adways.net/entry/2023/02/03/120000`
  - ECS→GCP（BigQuery/GCS等）を前提にした、導入の実録・比較が読める

---

## 公式ドキュメント（英語可：安定して参照できるURL）

- **Workload Identity Federation（概説）**
  - `https://cloud.google.com/iam/docs/workload-identity-federation`

- **Workload Identity Federation with other clouds（AWS含む）**
  - `https://cloud.google.com/iam/docs/workload-identity-federation-with-other-clouds`
  - AWSの項（同ページ内）: `https://cloud.google.com/iam/docs/configuring-workload-identity-federation#aws`

- **Impersonation（サービスアカウント偽装）**
  - `https://cloud.google.com/iam/docs/workload-identity-federation#impersonation`

- **Vertex AI ドキュメント**
  - `https://cloud.google.com/vertex-ai/docs`

---

## 使い分けメモ（ECS/Fargateで “ハマらない” ための判断）

- **パターンB（推奨）**: アプリ側でAWS SDKのcredential chainを使い、`AwsSecurityCredentialsProvider` を差し込む
  - 期限更新に強い（環境変数固定で死なない）
  - 追加バイナリ不要
- **パターンA**: `credential_source.executable` に寄せる（ヘルパで subject_token を生成）
  - アプリ改修を減らせるが、配布/監査が増える
- **パターンC**: 一時クレデンシャルを環境変数に注入（※更新必須）
  - “1回注入” は確実に期限切れで落ちるため、更新機構が要る

（詳細は `WIF_FARGATE.md` 参照）

