package feed

type WireService interface {
	Candidates() []string
	Available() bool
}
