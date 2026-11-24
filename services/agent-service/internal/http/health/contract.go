package health

//go:generate go run github.com/matryer/moq@v0.8.1 -rm -out mocks_test.go . Pinger Readiness

import "context"

type (
	Pinger    interface{ Ping(context.Context) error }
	Readiness interface{ Ready(context.Context) error }
)
