// Package assistantrpc connects each caller through its own mounted Unix socket.
package assistantrpc

import (
	"errors"
	"net/url"
	"path/filepath"
	"strings"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/local"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/telemetry"
)

func Dial(target string) (*grpc.ClientConn, error) {
	endpoint, err := url.Parse(target)
	if err != nil || endpoint.Scheme != "unix" || endpoint.Host != "" || endpoint.User != nil || endpoint.RawQuery != "" || endpoint.Fragment != "" || !filepath.IsAbs(endpoint.Path) || strings.HasPrefix(endpoint.Path, "//") {
		return nil, errors.New("assistant requires a private Unix socket")
	}
	return grpc.NewClient("unix://"+endpoint.Path, grpc.WithTransportCredentials(local.NewCredentials()),
		grpc.WithUnaryInterceptor(telemetry.GRPCClient))
}
