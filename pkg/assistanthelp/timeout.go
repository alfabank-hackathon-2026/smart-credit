package assistanthelp

import (
	"os"
	"time"
)

func rpcTimeout() time.Duration {
	timeout, err := time.ParseDuration(os.Getenv("ASSISTANT_HELP_TIMEOUT"))
	if err != nil || timeout <= 0 || timeout > 45*time.Second {
		return 5 * time.Second
	}
	return timeout
}
