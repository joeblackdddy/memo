package main

import (
	"context"
	"encoding/base64"
	"fmt"
	"log"
	"os"

	"cloud.google.com/go/auth"
	"cloud.google.com/go/auth/credentials"
	"cloud.google.com/go/auth/credentials/externalaccount"
	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"google.golang.org/genai"
)

const cloudPlatformScope = "https://www.googleapis.com/auth/cloud-platform"

// ecsCredentialsProvider は AWS SDK v2 のデフォルト credential chain を
// externalaccount.AwsSecurityCredentialsProvider として公開します。
// ECS/Fargate では AWS_CONTAINER_CREDENTIALS_RELATIVE_URI / AWS_CONTAINER_CREDENTIALS_FULL_URI を
// AWS SDK が自動で処理するため、EC2 IMDS への依存がなくなります（WIF_FARGATE.md パターンB）。
type ecsCredentialsProvider struct {
	cfg aws.Config
}

func newECSCredentialsProvider(ctx context.Context) (*ecsCredentialsProvider, error) {
	cfg, err := awsconfig.LoadDefaultConfig(ctx)
	if err != nil {
		return nil, fmt.Errorf("AWS config: %w", err)
	}
	return &ecsCredentialsProvider{cfg: cfg}, nil
}

func (p *ecsCredentialsProvider) AwsRegion(ctx context.Context, _ *externalaccount.RequestOptions) (string, error) {
	if p.cfg.Region != "" {
		return p.cfg.Region, nil
	}
	return "", fmt.Errorf("AWS region が未設定です。ECS タスク定義で AWS_REGION を指定してください")
}

func (p *ecsCredentialsProvider) AwsSecurityCredentials(ctx context.Context, _ *externalaccount.RequestOptions) (*externalaccount.AwsSecurityCredentials, error) {
	v, err := p.cfg.Credentials.Retrieve(ctx)
	if err != nil {
		return nil, fmt.Errorf("AWS credentials: %w", err)
	}
	return &externalaccount.AwsSecurityCredentials{
		AccessKeyID:     v.AccessKeyID,
		SecretAccessKey: v.SecretAccessKey,
		SessionToken:    v.SessionToken,
	}, nil
}

// credentialsFromEnv は以下の優先順で GCP credentials を返します。
//
//  1. GCP_SA_KEY_JSON / GCP_SA_KEY_JSON_B64 — サービスアカウントキーを直接注入
//  2. GCP_WIF_AUDIENCE — WIF (Fargate パターンB): ECS タスクロールで GCP 認証
//  3. nil — ADC（GOOGLE_APPLICATION_CREDENTIALS 等）を genai クライアントに任せる
func credentialsFromEnv(ctx context.Context) (*auth.Credentials, error) {
	// 優先度1: SA キー JSON（生 or Base64）
	if v := os.Getenv("GCP_SA_KEY_JSON"); v != "" {
		return credentials.NewCredentialsFromJSON(credentials.ServiceAccount, []byte(v), &credentials.DetectOptions{
			Scopes: []string{cloudPlatformScope},
		})
	}
	if v := os.Getenv("GCP_SA_KEY_JSON_B64"); v != "" {
		b, err := base64.StdEncoding.DecodeString(v)
		if err != nil {
			return nil, fmt.Errorf("invalid GCP_SA_KEY_JSON_B64: %w", err)
		}
		return credentials.NewCredentialsFromJSON(credentials.ServiceAccount, b, &credentials.DetectOptions{
			Scopes: []string{cloudPlatformScope},
		})
	}

	// 優先度2: WIF via AWS SDK credential chain (Fargate パターンB)
	// AWS_CONTAINER_CREDENTIALS_* は AWS SDK が自動で処理する。
	if audience := os.Getenv("GCP_WIF_AUDIENCE"); audience != "" {
		provider, err := newECSCredentialsProvider(ctx)
		if err != nil {
			return nil, fmt.Errorf("WIF credential provider: %w", err)
		}
		opts := &externalaccount.Options{
			Audience:                       audience,
			SubjectTokenType:               "urn:ietf:params:aws:token-type:aws4_request",
			Scopes:                         []string{cloudPlatformScope},
			AwsSecurityCredentialsProvider: provider,
		}
		if saURL := os.Getenv("GCP_WIF_SA_IMPERSONATION_URL"); saURL != "" {
			opts.ServiceAccountImpersonationURL = saURL
		}
		return externalaccount.NewCredentials(opts)
	}

	// 優先度3: ADC (GOOGLE_APPLICATION_CREDENTIALS 等) — genai クライアントが自動解決
	return nil, nil
}

func main() {
	s := "こんにちわ、天気がいいですね"

	ctx := context.Background()

	cc := &genai.ClientConfig{
		Project:  os.Getenv("GOOGLE_CLOUD_PROJECT"),
		Location: os.Getenv("GOOGLE_CLOUD_LOCATION"),
		Backend:  genai.BackendVertexAI,
	}
	if creds, err := credentialsFromEnv(ctx); err != nil {
		log.Fatalf("credentials: %v", err)
	} else if creds != nil {
		cc.Credentials = creds
	}

	client, err := genai.NewClient(ctx, cc)
	if err != nil {
		log.Fatalf("genai client: %v", err)
	}

	prompt := fmt.Sprintf("Translate the following Japanese text to English. Output only the translation, nothing else.\n\n%s", s)

	result, err := client.Models.GenerateContent(ctx, "gemini-2.5-flash", genai.Text(prompt), nil)
	if err != nil {
		log.Fatalf("generate content: %v", err)
	}

	fmt.Print(result.Text())
}
