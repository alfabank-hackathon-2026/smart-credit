package clientservice

//go:generate go run github.com/matryer/moq@v0.8.1 -rm -out mocks_test.go . ServiceIdentity

type ServiceIdentity interface {
	Token() (string, error)
}
