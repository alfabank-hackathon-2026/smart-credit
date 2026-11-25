package migrations_test

import (
	"os"
	"strconv"
	"strings"
	"testing"
)

func TestMigrationVersionsAreUnique(t *testing.T) {
	files, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}

	versions := make(map[int64]string)
	for _, file := range files {
		if file.IsDir() || !strings.HasSuffix(file.Name(), ".sql") {
			continue
		}

		prefix, _, ok := strings.Cut(file.Name(), "_")
		version, err := strconv.ParseInt(prefix, 10, 64)
		if !ok || err != nil || version < 1 {
			t.Errorf("invalid migration filename: %s", file.Name())
			continue
		}

		if previous, ok := versions[version]; ok {
			t.Errorf("duplicate migration version %d: %s and %s", version, previous, file.Name())
		}

		versions[version] = file.Name()
	}
}
