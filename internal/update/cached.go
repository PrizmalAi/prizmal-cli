package update

import "time"

// CachedCheck is the release check's cache as a reader sees it: the build the
// record belongs to, the moment the last query was attempted, and the release
// that query found. It is a read of update-check.json and nothing else, so a
// reader that must not write, or must not ask the network, can still say what
// the last check left.
type CachedCheck struct {
	// Current is the version of the build that wrote the record.
	Current string
	// Checked is when that build last attempted the query.
	Checked time.Time
	// Latest is the release the query found, empty when it found none.
	Latest string
	// Present reports whether a record exists at all.
	Present bool
}

// ReadCachedCheck reads the cached release check beside the config file. A
// missing or unreadable record answers the zero CachedCheck with Present false:
// nothing has checked yet, which is a fact the caller reports rather than an
// error it fails on.
func ReadCachedCheck() CachedCheck {
	c := defaultState().read()
	if c.Current == "" && c.Checked == 0 && c.Latest == "" {
		return CachedCheck{}
	}
	check := CachedCheck{Current: c.Current, Latest: c.Latest, Present: true}
	// A record with no numeric stamp (an older schema, or a partial write) has
	// no check time to report: time.Unix(0, 0) would read as 1970.
	if c.Checked != 0 {
		check.Checked = time.Unix(c.Checked, 0)
	}
	return check
}
