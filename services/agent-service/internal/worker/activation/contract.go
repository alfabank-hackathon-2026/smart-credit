package activationworker

//go:generate go run github.com/matryer/moq@v0.8.1 -rm -out mocks_test.go . Runner

import "context"

type Runner interface {
	RunOnce(context.Context) (bool, error)
}
