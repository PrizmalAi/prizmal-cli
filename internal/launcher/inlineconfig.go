package launch

import (
	"fmt"
	"os"
	"sort"
)

// InlineConfigMaxBytes bounds a config handed to a harness in one environment
// variable. Windows holds a variable to 32,767 characters, its name and value
// together, and refuses to start the child past that. The rest of the bound is
// room for the name.
const InlineConfigMaxBytes = 32*1024 - 256

// FitInlineConfig builds an inline config that carries as many of models as
// InlineConfigMaxBytes allows, dropping from the end. models[0] is the launch's
// own model and always stays, whatever it takes: a launch with a short picker
// still works, and one without its model does not. It says on stderr how many
// models the harness's picker will miss.
func FitInlineConfig(models []LaunchModel, build func([]LaunchModel) (string, error)) (string, error) {
	content, err := build(models)
	if err != nil || len(content) <= InlineConfigMaxBytes || len(models) < 2 {
		return content, err
	}
	// The first count that overflows, in 2..len(models): the config grows with
	// every model, and the whole list is known to overflow.
	over := 2 + sort.Search(len(models)-2, func(i int) bool {
		c, buildErr := build(models[:i+2])
		return buildErr != nil || len(c) > InlineConfigMaxBytes
	})
	keep := over - 1
	_, _ = fmt.Fprintf(os.Stderr, "prizmal: the model list is too long for one launch, so the harness lists the first %d of %d models; name another with --model\n",
		keep, len(models))
	return build(models[:keep])
}
