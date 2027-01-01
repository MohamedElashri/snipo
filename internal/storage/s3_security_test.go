package storage

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

func TestDownloadSizeLimit(t *testing.T) {
	for _, chunked := range []bool{false, true} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if chunked {
				w.(http.Flusher).Flush()
			} else {
				w.Header().Set("Content-Length", "4096")
			}
			_, _ = w.Write([]byte(strings.Repeat("x", 4096)))
		}))
		client := s3.NewFromConfig(aws.Config{Region: "us-east-1", Credentials: credentials.NewStaticCredentialsProvider("fixture", "fixture", "")}, func(o *s3.Options) { o.BaseEndpoint = aws.String(server.URL); o.UsePathStyle = true })
		store := &S3Storage{client: client, bucket: "test"}
		if _, err := store.Download(context.Background(), "backup.json", 1024); !errors.Is(err, ErrObjectTooLarge) {
			t.Errorf("chunked=%v: %v", chunked, err)
		}
		content, err := store.Download(context.Background(), "backup.json", 4096)
		if err != nil || len(content) != 4096 {
			t.Errorf("bounded valid download: %d, %v", len(content), err)
		}
		server.Close()
	}
}

func TestS3EndpointValidationAndMetadataBlocking(t *testing.T) {
	blocked := []string{
		"169.254.169.254",
		"169.254.169.254:80",
		"[::ffff:169.254.169.254]",
		"[fd00:ec2::254]",
		"100.100.100.200",
		"metadata.google.internal",
		"metadata.goog.",
	}
	for _, endpoint := range blocked {
		if _, err := parseS3Endpoint(endpoint, false); !errors.Is(err, ErrBlockedEndpoint) {
			t.Errorf("parseS3Endpoint(%q) = %v, want ErrBlockedEndpoint", endpoint, err)
		}
	}

	invalid := []string{"", "https://s3.amazonaws.com", "user:pass@s3.amazonaws.com"}
	for _, endpoint := range invalid {
		if _, err := parseS3Endpoint(endpoint, true); !errors.Is(err, ErrInvalidEndpoint) {
			t.Errorf("parseS3Endpoint(%q) = %v, want ErrInvalidEndpoint", endpoint, err)
		}
	}

	allowed := []string{"s3.amazonaws.com", "minio:9000", "127.0.0.1:9000", "192.168.1.10:9000"}
	for _, endpoint := range allowed {
		if _, err := parseS3Endpoint(endpoint, false); err != nil {
			t.Errorf("parseS3Endpoint(%q) unexpected error: %v", endpoint, err)
		}
	}

	if !isBlockedMetadataAddr(netip.MustParseAddr("::ffff:169.254.169.254")) {
		t.Error("expected IPv4-mapped metadata IP to be blocked")
	}
	if isBlockedMetadataAddr(netip.MustParseAddr("127.0.0.1")) {
		t.Error("loopback should remain allowed for self-hosted MinIO")
	}
}

func TestS3HTTPClientPolicy(t *testing.T) {
	client := newS3HTTPClient()
	if client.Timeout != s3RequestTimeout {
		t.Fatalf("Timeout = %v, want %v", client.Timeout, s3RequestTimeout)
	}

	httpsURL, _ := url.Parse("https://s3.example.com/bucket/key")
	httpURL, _ := url.Parse("http://s3.example.com/bucket/key")
	metadataURL, _ := url.Parse("https://169.254.169.254/latest/meta-data/")

	if err := client.CheckRedirect(&http.Request{URL: httpURL}, []*http.Request{{URL: httpsURL}}); err == nil {
		t.Error("expected HTTPS -> HTTP redirect downgrade to be rejected")
	}
	if err := client.CheckRedirect(&http.Request{URL: metadataURL}, []*http.Request{{URL: httpsURL}}); !errors.Is(err, ErrBlockedEndpoint) {
		t.Errorf("expected metadata redirect to be blocked, got %v", err)
	}
	via := []*http.Request{{URL: httpsURL}, {URL: httpsURL}, {URL: httpsURL}}
	if err := client.CheckRedirect(&http.Request{URL: httpsURL}, via); err == nil {
		t.Error("expected redirect limit to be enforced")
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	defer server.Close()
	resp, err := client.Get(server.URL)
	if err != nil {
		t.Fatalf("expected loopback httptest server to work: %v", err)
	}
	_ = resp.Body.Close()
}
