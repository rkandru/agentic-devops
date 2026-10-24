package s3store_test

import (
	"context"
	"fmt"
	"io"
	"os"
	"sort"
	"sync/atomic"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/rkandru/agentic-devops/src/factory-dispatcher/dispatchertest"
	"github.com/rkandru/agentic-devops/src/factory-dispatcher/s3store"
)

var (
	server      *dispatchertest.S3Server
	bucketCount atomic.Int64
)

func TestMain(m *testing.M) {
	ctx := context.Background()
	var err error
	if server, err = dispatchertest.StartS3(ctx); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	code := m.Run()
	_ = server.Stop(ctx)
	os.Exit(code)
}

// rawClient is an S3 client that does not go through the adapter, to look at
// what the adapter really wrote.
func rawClient(t *testing.T) *s3.Client {
	t.Helper()
	cfg, err := awsconfig.LoadDefaultConfig(context.Background(),
		awsconfig.WithRegion("us-east-1"),
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider("test", "test", "")))
	if err != nil {
		t.Fatal(err)
	}
	return s3.NewFromConfig(cfg, func(o *s3.Options) {
		o.BaseEndpoint = aws.String(server.Endpoint)
		o.UsePathStyle = true
	})
}

func newBucket(t *testing.T) string {
	t.Helper()
	bucket := fmt.Sprintf("artifacts-%d", bucketCount.Add(1))
	if _, err := rawClient(t).CreateBucket(context.Background(), &s3.CreateBucketInput{Bucket: aws.String(bucket)}); err != nil {
		t.Fatal(err)
	}
	return bucket
}

func newStore(t *testing.T, bucket string) *s3store.Store {
	t.Helper()
	store, err := s3store.New(context.Background(), s3store.Config{
		Bucket: bucket, Prefix: "factory-local/", Region: "us-east-1", Endpoint: server.Endpoint,
		AccessKeyID: "test", SecretAccessKey: "test",
	})
	if err != nil {
		t.Fatal(err)
	}
	return store
}

func TestPutWritesToTheConfiguredBucketAndPrefix(t *testing.T) {
	bucket := newBucket(t)
	store := newStore(t, bucket)
	key := "runs/rkandru/factory-sandbox/7/run-1/result.json"

	if err := store.Put(context.Background(), key, []byte(`{"status":"done"}`)); err != nil {
		t.Fatal(err)
	}

	out, err := rawClient(t).ListObjectsV2(context.Background(), &s3.ListObjectsV2Input{Bucket: aws.String(bucket)})
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, o := range out.Contents {
		keys = append(keys, *o.Key)
	}
	sort.Strings(keys)
	if len(keys) != 1 || keys[0] != "factory-local/"+key {
		t.Fatalf("bucket holds %q, want exactly factory-local/%s", keys, key)
	}
	obj, err := rawClient(t).GetObject(context.Background(), &s3.GetObjectInput{Bucket: aws.String(bucket), Key: aws.String(keys[0])})
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(obj.Body)
	if string(body) != `{"status":"done"}` {
		t.Errorf("object body = %q", body)
	}
}

func TestGetReturnsWhatPutStoredAndFailsForAMissingKey(t *testing.T) {
	store := newStore(t, newBucket(t))
	data := []byte{0, 1, 2, 255, 'b', 'u', 'n', 'd', 'l', 'e'}

	if err := store.Put(context.Background(), "a/b.bundle", data); err != nil {
		t.Fatal(err)
	}

	got, err := store.Get(context.Background(), "a/b.bundle")
	if err != nil || string(got) != string(data) {
		t.Errorf("Get = %q, %v; want the bytes that were put", got, err)
	}
	if _, err := store.Get(context.Background(), "a/missing"); err == nil {
		t.Error("Get of a key that was never put succeeded")
	}
}

func TestPrefixWithoutATrailingSlashStillSeparatesTheKey(t *testing.T) {
	bucket := newBucket(t)
	store, err := s3store.New(context.Background(), s3store.Config{
		Bucket: bucket, Prefix: "factory-local", Region: "us-east-1", Endpoint: server.Endpoint,
		AccessKeyID: "test", SecretAccessKey: "test",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Put(context.Background(), "runs/x", []byte("1")); err != nil {
		t.Fatal(err)
	}
	out, err := rawClient(t).ListObjectsV2(context.Background(), &s3.ListObjectsV2Input{Bucket: aws.String(bucket)})
	if err != nil || len(out.Contents) != 1 || *out.Contents[0].Key != "factory-local/runs/x" {
		t.Errorf("objects = %v, %v; want factory-local/runs/x", out.Contents, err)
	}
}

func TestHalfAPairOfKeysIsAConfigError(t *testing.T) {
	_, err := s3store.New(context.Background(), s3store.Config{Bucket: "b", Region: "us-east-1", AccessKeyID: "only-id"})
	if err == nil {
		t.Error("New accepted an access key id without a secret")
	}
}
