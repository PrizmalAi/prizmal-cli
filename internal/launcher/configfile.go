package launch

// ConfigFile is what a harness's own configuration says about the endpoint
// prizmal wrote there. It is a read: nothing in this package writes it.
type ConfigFile struct {
	// Subject is the path doctor prints: the file, or the directory a harness
	// keeps its provider settings in.
	Subject string
	// Present reports whether the file exists at all.
	Present bool
	// Endpoint is the URL stored there, empty when no prizmal entry exists.
	Endpoint string
	// Owned reports that the entry is prizmal's own, so comparing it with this
	// Switch says something. An entry somebody else wrote is not a mismatch.
	Owned bool
	// Unreadable reports a file that exists and does not parse.
	Unreadable bool
}

// ConfigFileRunner is a runner whose configuration names the endpoint and can
// report what that file says without writing it. A runner that does not
// implement it writes no file that names a Switch, and doctor reports that as
// "no file" rather than as a match it cannot make.
type ConfigFileRunner interface {
	ConfigFile() (ConfigFile, error)
}
