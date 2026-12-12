package common

// LiveProbeStreamEnd is an attempt-local observation of the upstream protocol,
// separate from transport EOF, billing, and the relay's downstream stop frames.
type LiveProbeStreamEnd uint8

const (
	LiveProbeStreamUntracked LiveProbeStreamEnd = iota
	LiveProbeStreamUnconfirmed
	LiveProbeStreamComplete
)

// LiveModelProbeEstimate is channel-independent and immutable. Keep only
// counts and boundary flags so retries never hold an extra copy of the prompt.
type LiveModelProbeEstimate struct {
	Tokens            int
	HasMedia          bool
	UncertainBoundary bool
}

// LiveModelProbeAttempt belongs to a single selected channel (or hedge lane).
// Response handlers update it before delivering a usage-bearing frame.
type LiveModelProbeAttempt struct {
	ChannelID        int
	ChannelName      string
	Expected         int
	AlertEnabled     bool
	EnforceEnabled   bool
	SkipMedia        bool
	ThresholdPercent int
	MinDelta         int
	CooldownMinutes  int
	HasMedia         bool
	Uncertain        bool
	Counted          bool
	Action           string
	Actual           int
	Tolerance        int
	ActualModel      string
}

func (p *LiveModelProbeAttempt) CanEnforce() bool {
	return p != nil && p.EnforceEnabled && !p.Uncertain && !(p.HasMedia && p.SkipMedia)
}
