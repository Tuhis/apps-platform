package registrar

import (
	"errors"
	"regexp"
	"strings"
)

// nameRE leaves no room for one of the login's IDs, which are UUIDs of 36
// characters, or 32 without the dashes. The operator's commands take a name or
// an ID.
var nameRE = regexp.MustCompile(`^[a-z][a-z0-9_-]{2,29}$`)

// reserved are names that could be taken for someone who speaks for the platform.
// Neither the whole name nor a part between - and _ may be one, digits aside: so
// admin-1, a_d_m_i_n and support-team are refused too.
var reserved = map[string]bool{}

func init() {
	for _, n := range strings.Fields(`
		abuse account accounts admin administrator admins anonymous api app apps auth billing bot console contact
		everyone guest help helpdesk host hostmaster info invite invites ioio ioiovibe keycloak login mail
		moderator nobody noreply official operator owner platform postmaster publish publisher registrar root
		security service signup staff support sysadmin system team test user users viewer webmaster www`) {
		reserved[n] = true
	}
}

// CheckName says what is wrong with a new account's name. That it is in use, only
// the login knows.
func CheckName(name string) error {
	if !nameRE.MatchString(name) {
		return errors.New("a username must be 3 to 30 of a-z, 0-9, - and _, and start with a letter")
	}
	// "service" also covers service-account-..., as Keycloak calls the clients
	// that have rights of their own.
	letters := strings.NewReplacer("0", "", "1", "", "2", "", "3", "", "4", "", "5", "", "6", "", "7", "", "8", "", "9", "").Replace(name)
	parts := strings.FieldsFunc(letters, func(r rune) bool { return r == '-' || r == '_' })
	for _, p := range append(parts, strings.Join(parts, "")) {
		if reserved[p] {
			return errors.New("this username is reserved, as it could be taken for someone who speaks for the platform")
		}
	}
	return nil
}
