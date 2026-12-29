package hold

import "os"

// mine is for Linux: here the folder is in the profile of the account, and an administrator who works in it changes nothing about its rights.
func mine(dir string) error {
	if _, err := os.ReadDir(dir); err != nil && !isGone(err) {
		return err
	}
	return nil
}
