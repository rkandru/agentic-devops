package dispatchertest

import (
	"context"
	"fmt"

	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
)

// S3Server is a real S3-compatible server (SeaweedFS in a container). It does
// not check credentials.
type S3Server struct {
	container testcontainers.Container
	// Endpoint is the server's base URL.
	Endpoint string
}

// StartS3 starts the server. Call Stop when done.
func StartS3(ctx context.Context) (*S3Server, error) {
	c, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image:        "chrislusf/seaweedfs:latest",
			Cmd:          []string{"server", "-s3", "-dir=/data", "-volume.max=0"},
			ExposedPorts: []string{"8333/tcp"},
			WaitingFor:   wait.ForHTTP("/status").WithPort("8333/tcp").WithStatusCodeMatcher(func(int) bool { return true }),
		},
		Started: true,
	})
	if err != nil {
		return nil, fmt.Errorf("start s3 container: %w", err)
	}
	host, err := c.Host(ctx)
	if err != nil {
		return nil, err
	}
	port, err := c.MappedPort(ctx, "8333/tcp")
	if err != nil {
		return nil, err
	}
	return &S3Server{container: c, Endpoint: fmt.Sprintf("http://%s:%s", host, port.Port())}, nil
}

// Stop terminates the container.
func (s *S3Server) Stop(ctx context.Context) error { return s.container.Terminate(ctx) }
