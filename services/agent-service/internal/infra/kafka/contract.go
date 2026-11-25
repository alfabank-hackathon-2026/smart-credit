package kafkapublisher

//go:generate go run github.com/matryer/moq@v0.8.1 -rm -out mocks_test.go . broker:BrokerMock

import (
	"context"

	"github.com/twmb/franz-go/pkg/kgo"
)

type broker interface {
	ProduceSync(context.Context, ...*kgo.Record) kgo.ProduceResults
	Close()
}
