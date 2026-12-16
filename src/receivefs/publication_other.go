//go:build !linux && !darwin

package receivefs

func (r *Root) publishAfterLinkError(staged, destination string, linkErr error) error {
	return linkErr
}
