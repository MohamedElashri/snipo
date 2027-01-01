package storage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

var (
	ErrObjectTooLarge   = errors.New("object exceeds download size limit")
	ErrInvalidEndpoint  = errors.New("invalid S3 endpoint")
	ErrBlockedEndpoint  = errors.New("S3 endpoint points to a blocked metadata address")
	s3MetadataPrefixes  = []netip.Prefix{
		netip.MustParsePrefix("169.254.0.0/16"),
		netip.MustParsePrefix("100.100.100.200/32"),
		netip.MustParsePrefix("fd00:ec2::254/128"),
	}
	s3MetadataHostnames = map[string]struct{}{
		"metadata.google.internal": {},
		"metadata.goog":            {},
	}
)

const (
	s3RequestTimeout  = 5 * time.Minute
	s3DialTimeout     = 10 * time.Second
	s3TLSTimeout      = 10 * time.Second
	s3HeaderTimeout   = 30 * time.Second
	s3MaxRedirects    = 3
)

func isBlockedMetadataAddr(addr netip.Addr) bool {
	addr = addr.Unmap()
	for _, prefix := range s3MetadataPrefixes {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}

func validateS3Host(host string) error {
	h := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if h == "" {
		return ErrInvalidEndpoint
	}
	if _, blocked := s3MetadataHostnames[h]; blocked {
		return ErrBlockedEndpoint
	}
	if addr, err := netip.ParseAddr(h); err == nil && isBlockedMetadataAddr(addr) {
		return ErrBlockedEndpoint
	}
	return nil
}

func parseS3Endpoint(endpoint string, useSSL bool) (string, error) {
	raw := strings.TrimSpace(endpoint)
	if raw == "" {
		return "", ErrInvalidEndpoint
	}
	if strings.Contains(raw, "://") {
		return "", fmt.Errorf("%w: scheme must be controlled by UseSSL", ErrInvalidEndpoint)
	}
	scheme := "https"
	if !useSSL {
		scheme = "http"
	}
	endpointURL := fmt.Sprintf("%s://%s", scheme, raw)
	parsed, err := url.Parse(endpointURL)
	if err != nil || parsed.Host == "" || parsed.User != nil {
		return "", ErrInvalidEndpoint
	}
	if err := validateS3Host(parsed.Hostname()); err != nil {
		return "", err
	}
	return endpointURL, nil
}

func newS3HTTPClient() *http.Client {
	dialer := &net.Dialer{
		Timeout:   s3DialTimeout,
		KeepAlive: 30 * time.Second,
	}
	var transport *http.Transport
	if base, ok := http.DefaultTransport.(*http.Transport); ok {
		transport = base.Clone()
	} else {
		transport = &http.Transport{}
	}
	transport.TLSHandshakeTimeout = s3TLSTimeout
	transport.ResponseHeaderTimeout = s3HeaderTimeout
	transport.IdleConnTimeout = 90 * time.Second
	transport.MaxIdleConns = 10
	transport.ForceAttemptHTTP2 = true
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		if err := validateS3Host(host); err != nil {
			return nil, err
		}
		if addr, err := netip.ParseAddr(host); err == nil {
			return dialer.DialContext(ctx, network, net.JoinHostPort(addr.Unmap().String(), port))
		}
		ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		if err != nil {
			return nil, err
		}
		if len(ips) == 0 {
			return nil, ErrInvalidEndpoint
		}
		for _, ip := range ips {
			if isBlockedMetadataAddr(ip) {
				return nil, ErrBlockedEndpoint
			}
		}
		var lastErr error
		for _, ip := range ips {
			conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
			if dialErr == nil {
				return conn, nil
			}
			lastErr = dialErr
		}
		return nil, lastErr
	}

	return &http.Client{
		Timeout:   s3RequestTimeout,
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= s3MaxRedirects {
				return errors.New("too many S3 redirects")
			}
			if len(via) > 0 && via[0].URL.Scheme == "https" && req.URL.Scheme != "https" {
				return errors.New("refusing insecure S3 redirect")
			}
			if req.URL.User != nil {
				return ErrInvalidEndpoint
			}
			return validateS3Host(req.URL.Hostname())
		},
	}
}

// S3Config holds S3 storage configuration
type S3Config struct {
	Endpoint        string
	AccessKeyID     string
	SecretAccessKey string
	Bucket          string
	Region          string
	UseSSL          bool
}

// S3Storage provides S3-compatible object storage operations
type S3Storage struct {
	client *s3.Client
	bucket string
}

// ObjectInfo represents information about an S3 object
type ObjectInfo struct {
	Key          string
	Size         int64
	LastModified time.Time
}

// NewS3Storage creates a new S3 storage client
func NewS3Storage(cfg S3Config) (*S3Storage, error) {
	endpointURL, err := parseS3Endpoint(cfg.Endpoint, cfg.UseSSL)
	if err != nil {
		return nil, err
	}

	httpClient := newS3HTTPClient()

	// Load AWS config
	awsCfg, err := config.LoadDefaultConfig(context.Background(),
		config.WithRegion(cfg.Region),
		config.WithHTTPClient(httpClient),
		config.WithCredentialsProvider(credentials.NewStaticCredentialsProvider(
			cfg.AccessKeyID,
			cfg.SecretAccessKey,
			"",
		)),
	)
	if err != nil {
		return nil, fmt.Errorf("failed to load AWS config: %w", err)
	}

	// Create S3 client with service-specific endpoint and path-style addressing
	client := s3.NewFromConfig(awsCfg, func(o *s3.Options) {
		o.BaseEndpoint = aws.String(endpointURL)
		o.UsePathStyle = true
		o.HTTPClient = httpClient
	})

	// Ensure bucket exists
	ctx := context.Background()
	_, err = client.HeadBucket(ctx, &s3.HeadBucketInput{
		Bucket: aws.String(cfg.Bucket),
	})
	if err != nil {
		// Try to create the bucket if it doesn't exist
		var notFound *types.NotFound
		if errors.As(err, &notFound) {
			_, createErr := client.CreateBucket(ctx, &s3.CreateBucketInput{
				Bucket: aws.String(cfg.Bucket),
			})
			if createErr != nil {
				return nil, fmt.Errorf("failed to create bucket: %w", createErr)
			}
		} else {
			return nil, fmt.Errorf("failed to check bucket: %w", err)
		}
	}

	return &S3Storage{client: client, bucket: cfg.Bucket}, nil
}

// Upload uploads content to S3
func (s *S3Storage) Upload(ctx context.Context, key string, content []byte, contentType string) error {
	_, err := s.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket:      aws.String(s.bucket),
		Key:         aws.String(key),
		Body:        bytes.NewReader(content),
		ContentType: aws.String(contentType),
	})
	return err
}

// Download retrieves content from S3
func (s *S3Storage) Download(ctx context.Context, key string, maxBytes int64) ([]byte, error) {
	if maxBytes <= 0 {
		return nil, ErrObjectTooLarge
	}
	result, err := s.client.GetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		return nil, fmt.Errorf("failed to get object: %w", err)
	}
	defer func() {
		if err := result.Body.Close(); err != nil {
			slog.Error("failed to close S3 object body", "error", err)
		}
	}()

	if result.ContentLength != nil && *result.ContentLength > maxBytes {
		return nil, ErrObjectTooLarge
	}
	content, err := io.ReadAll(io.LimitReader(result.Body, maxBytes+1))
	if int64(len(content)) > maxBytes {
		return nil, ErrObjectTooLarge
	}
	if err != nil {
		return nil, fmt.Errorf("failed to read object: %w", err)
	}

	return content, nil
}

// Delete removes an object from S3
func (s *S3Storage) Delete(ctx context.Context, key string) error {
	_, err := s.client.DeleteObject(ctx, &s3.DeleteObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(key),
	})
	return err
}

// List returns objects with given prefix
func (s *S3Storage) List(ctx context.Context, prefix string) ([]ObjectInfo, error) {
	var objects []ObjectInfo

	paginator := s3.NewListObjectsV2Paginator(s.client, &s3.ListObjectsV2Input{
		Bucket: aws.String(s.bucket),
		Prefix: aws.String(prefix),
	})

	for paginator.HasMorePages() {
		page, err := paginator.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("failed to list objects: %w", err)
		}

		for _, obj := range page.Contents {
			objects = append(objects, ObjectInfo{
				Key:          aws.ToString(obj.Key),
				Size:         aws.ToInt64(obj.Size),
				LastModified: aws.ToTime(obj.LastModified),
			})
		}
	}

	return objects, nil
}
