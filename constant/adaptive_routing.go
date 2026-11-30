package constant

import "time"

// AdaptiveStreamStallThreshold marks a single gap in meaningful upstream output.
const AdaptiveStreamStallThreshold = 2 * time.Second
