//go:build !windows

package receivefs

// Publisher publishes several staged files. Linking is cheap here, so every
// file uses PublishNew directly.
type Publisher struct{ root *Root }

func (r *Root) NewPublisher() *Publisher { return &Publisher{root: r} }

// Publish has the same contract as Root.PublishNew.
func (p *Publisher) Publish(staged, destination string) error {
	return p.root.PublishNew(staged, destination)
}

func (p *Publisher) Close() error { return nil }
