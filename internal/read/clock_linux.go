package read

import "time"

var begun = time.Now()

// Clock counts from any time on.
func Clock() time.Duration { return time.Since(begun) }
