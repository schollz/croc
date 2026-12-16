//go:build !linux && !darwin && !windows

package receivefs

func (r *Root) publishAfterLinkError(staged, destination string, linkErr error) error {
	return linkErr
}
