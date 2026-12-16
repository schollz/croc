//go:build !linux

package receivefs

func (r *Root) publishAfterLinkError(staged, destination string, linkErr error) error {
	return linkErr
}
