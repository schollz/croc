package cli

import "flag"

// parseArgs parses args into set. When shellComplete is true, parse errors are
// ignored so completion can continue with incomplete user-supplied options.
func parseArgs(set *flag.FlagSet, args []string, shellComplete bool) error {
	err := set.Parse(args)
	if shellComplete {
		return nil
	}
	return err
}
