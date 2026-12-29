package activity

import "time"

// defaultNowMs is the store's wall clock in Unix milliseconds.
func defaultNowMs() int64 { return time.Now().UnixMilli() }
