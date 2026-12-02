package launch

import (
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/PrizmalAi/prizmal-cli/internal/claudecode"
	"github.com/PrizmalAi/prizmal-cli/internal/tiers"
	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/list"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"golang.org/x/term"
)

// ErrNoModels is returned when the tenant serves nothing to pick from. It is
// a distinct error because the remedy differs from a failed fetch: the key is
// valid and the tenant is reachable, it simply has no models.
var ErrNoModels = errors.New("this switch key's tenant serves no models")

// StdinIsTerminal reports whether stdin is an interactive terminal. A launch
// with no model to send can only ask for one when a person is there to answer.
//
// It is a variable so tests can drive the interactive paths without a terminal,
// in the same way ModelPickerMenu and DefaultConfirmPrompt are. It lives here
// because that is the only reason the CLI asks: a menu needs a person, and
// opening a full-screen list on a pipe would read whatever arrives on stdin as
// keystrokes.
var StdinIsTerminal = func() bool {
	return term.IsTerminal(int(os.Stdin.Fd()))
}

// modelDisplayLabel is the row label for a model: its name without the [1m]
// decoration and without a leading claude- prefix, which is decoration the
// operator never chose. A name that is nothing but decoration falls back to
// the name it came from, so a row is never blank.
func modelDisplayLabel(name string) string {
	label := ModelNameWithoutSuffix(name)
	if len(label) >= len(claudecode.ModelPrefix) &&
		strings.EqualFold(label[:len(claudecode.ModelPrefix)], claudecode.ModelPrefix) {
		label = label[len(claudecode.ModelPrefix):]
	}
	if label == "" {
		return name
	}
	return label
}

// RouteName returns the catalog's name for a name an operator typed. A picker
// row's label drops the claude- prefix its model carries, so a person copying
// a row off the screen types "tier-opus" for the model the catalog lists as
// "claude-tier-opus". The prefix goes back on, and a name the catalog already
// carries is returned unchanged: a tenant whose config is named "tier-opus"
// keeps that spelling routing to its own config.
//
// Only a name the catalog lists is decorated. Anything else is the operator's
// own text, which the CLI does not rewrite.
func RouteName(catalog []LaunchModel, name string) string {
	return RouteNameFor(catalog, name, tiers.ConfigNames)
}

// RouteNameFor is RouteName for a harness whose rows carry vocab's words. A
// person who types a row's word, such as Codex's "sol", gets the tier's alias,
// because the Switch routes the alias and no harness word. A word whose tier
// the tenant holds no config for is left as typed. The launch sends it with a
// warning, and the Switch answers it.
//
// Claude Code's words are left alone: Claude Code resolves them to its own ids
// inside the client, and the launch maps those ids onto the alias.
func RouteNameFor(catalog []LaunchModel, name string, vocab tiers.Vocabulary) string {
	if len(catalog) == 0 || name == "" {
		return name
	}
	if _, ok := FindCatalogModel(catalog, name); ok {
		return name
	}
	if vocab != tiers.ClaudeCode {
		if tier, ok := vocab.FromWord(name); ok && holdsGeneric(catalog, tier) {
			return tier.Alias()
		}
	}
	if _, ok := FindCatalogModel(catalog, claudecode.ModelPrefix+name); ok {
		return claudecode.ModelPrefix + name
	}
	return name
}

// AliasFor is the name a launch should route for a harness word an operator
// typed, or name itself when no held tier answers it.
//
// Claude Code's vocabulary is the one whose words are not row names: it
// resolves opus, sonnet, haiku, fable, best and opusplan to its own ids inside
// the client, and the launch maps those ids onto the tenant's aliases. A
// launch model that is one of the words is not the id, so the launch keeps its
// own row for the word beside the tier's row, and the operator reads the same
// tier twice under two spellings. Resolving the word to the tier's held alias
// before the model list is built makes the launch name the tier's own row.
//
// A catalog name wins over the word. A tenant whose config is literally named
// opus keeps that config: the launch model is what ANTHROPIC_DEFAULT_OPUS_MODEL
// carries, so the word routes to it as it always has. A word whose tier the
// tenant does not hold is returned unchanged, because no alias routes it and
// the unheld-tier variables resolve it to the launch model.
//
// Every other vocabulary's words are labels for tiers whose aliases the Switch
// routes, and RouteNameFor resolves those before a list is built, so this
// leaves them alone.
func AliasFor(catalog []LaunchModel, name string, vocab tiers.Vocabulary) string {
	if vocab != tiers.ClaudeCode || len(catalog) == 0 || name == "" {
		return name
	}
	if _, ok := FindCatalogModel(catalog, name); ok {
		return name
	}
	tier, ok := claudecode.TierWord(ModelNameWithoutSuffix(name))
	if !ok {
		return name
	}
	generic, ok := claudecode.GenericTier(tier)
	if !ok || !holdsGeneric(catalog, generic) {
		return name
	}
	return generic.Alias()
}

// ModelRow is one row of the model picker, and one option of the launched
// harness's own picker. Label is what a person reads and Model is the id that
// routes. BehavesAs and Description are empty for a model with no tier word.
type ModelRow struct {
	Label       string
	Model       string
	BehavesAs   string
	Description string

	// tier is the row's Claude tier, empty for a model with none.
	Tier claudecode.Tier
	// Generic is the generic tier a tier alias's row stands for, empty for a
	// row that names a model.
	Generic tiers.Tier
	// keepLabel exempts the row from disambiguation. A Codex tier row is
	// named after its config, and its like word tells it from the config's
	// other tiers.
	keepLabel bool
	// like is the tier word a Codex tier row adds to its name when another
	// tier row shows the same config: "Sol-like".
	like string
}

// ModelRows builds the picker's rows from a switch catalog, with each generic
// tier row labelled by the tier's own name. It is the rows of a pick that names
// no harness.
func ModelRows(models []LaunchModel) []ModelRow {
	return ModelRowsFor(models, tiers.Generic)
}

// ModelRowsFor builds the rows a harness shows from a switch catalog.
//
// Rows are de-duplicated on the model id, so a catalog that lists the same
// model twice is not offered twice. Two distinct models whose labels collide
// fall back to their full names, because two identical labels leave an
// operator no way to tell the rows apart.
//
// A generic tier row's model is the tier's alias, the name the Switch routes,
// and its label is the harness's word for the tier: Opus in Claude Code, Sol in
// Codex. A vocabulary without words (pi, OpenCode, Cline) gets no tier rows at
// all, and the configs folded into them come back under their own names. The
// legacy claude-tier-<family> rows keep the labels they always had.
//
// A config the catalog folds into a tier has no row of its own, so the row it
// is folded into names it. Without that the config is listed by `--list` and
// absent from the picker, which reads as a name the key cannot route.
//
// A tier word in the model's name gives the row its tier's behavesAs and
// description, which shape how Claude Code runs and shows the model. Neither
// selects what serves the request: that is the Model id alone, resolved by
// the Switch.
func ModelRowsFor(models []LaunchModel, vocab tiers.Vocabulary) []ModelRow {
	rows := make([]ModelRow, 0, len(models))
	seen := make(map[string]bool, len(models))
	showsTiers := vocab.ShowsTiers()

	for _, m := range models {
		name := ModelNameWithoutSuffix(m.Name)
		generic := genericRowTier(m)
		if name == "" || seen[name] {
			continue
		}
		// A harness without tier words shows the tenant's models and
		// none of the aliases the CLI adds, so a config a tier row would stand
		// for keeps its own row.
		if !showsTiers && m.AddedTier {
			continue
		}
		if showsTiers && m.FoldedInto != "" {
			continue
		}
		seen[name] = true

		row := ModelRow{Label: modelDisplayLabel(name), Model: name, Description: m.Description}
		if generic != "" && showsTiers {
			row.Generic = generic
			row.Label = vocab.Word(generic)
			if vocab.LabelsByConfig() {
				row.Label, row.Description = configLabel(m, vocab, generic)
				row.keepLabel = true
				row.like = vocab.Like(generic)
			}
		}
		tier, ok := claudecode.Tier(m.Tier), m.Tier != ""
		if !ok && len(m.Tiers) > 0 {
			tier, ok = claudecode.FamilyOf(m.Tiers[0])
		}
		if !ok {
			tier, ok = claudecode.InferTier(name)
		}
		if ok {
			row.Tier = tier
			row.BehavesAs = claudecode.Profiles[tier].BehavesAs
			if row.Description == "" && !row.keepLabel {
				row.Description = claudecode.Profiles[tier].Description
			}
		}
		rows = append(rows, row)
	}

	disambiguateLabels(rows)
	nameSharedConfigRows(rows)
	return rows
}

// nameSharedConfigRows adds the tier word to every tier row whose config name
// another tier row shows too, so a model that serves two tiers reads
// "smart (Sol-like)" and "smart (Terra-like)", and the word leaves the
// description it would repeat. A name only one tier row shows stays plain.
func nameSharedConfigRows(rows []ModelRow) {
	counts := make(map[string]int, len(rows))
	for _, row := range rows {
		if row.like != "" {
			counts[row.Label]++
		}
	}
	for i := range rows {
		if rows[i].like != "" && counts[rows[i].Label] > 1 {
			rows[i].Label += " (" + rows[i].like + ")"
			rows[i].Description = strings.TrimPrefix(strings.TrimPrefix(rows[i].Description, rows[i].like), " · ")
		}
	}
}

// configLabel is a tier row's label and description in a vocabulary that
// names the row after its config: the model behind the tier, or the alias
// when none does, and "Sol-like" ahead of the config's own description.
func configLabel(m LaunchModel, vocab tiers.Vocabulary, tier tiers.Tier) (string, string) {
	label, desc := ModelNameWithoutSuffix(m.Name), m.Description
	if m.HeldBy != "" {
		label = m.HeldBy
		desc = strings.TrimPrefix(strings.TrimPrefix(desc, m.HeldBy), " · ")
	}
	return label, strings.TrimSuffix(vocab.Like(tier)+" · "+desc, " · ")
}

// genericRowTier returns the generic tier an entry's row stands for: the tier
// whose alias is the entry's own name. A model that serves tiers under other
// names is a config, and its row names it.
func genericRowTier(m LaunchModel) tiers.Tier {
	for _, tier := range m.Tiers {
		if ModelNamesSame(m.Name, tier.Alias()) {
			return tier
		}
	}
	return ""
}

// holdsGeneric reports whether the catalog has a row for the generic tier's
// alias, which it has when some config holds the tier.
func holdsGeneric(catalog []LaunchModel, tier tiers.Tier) bool {
	return slices.ContainsFunc(catalog, func(m LaunchModel) bool { return genericRowTier(m) == tier })
}

// disambiguateLabels makes every row's label unique, so an operator can tell
// two rows apart by the name shown.
//
// It runs to a fixed point rather than making one pass. One pass is not enough:
// a fallback label is itself a model id, and a model id can equal another row's
// stripped label. A catalog holding "claude-foo", "foo" and "claude-claude-foo"
// strips to a collision between the first two, whose fallback to full names
// then collides with the third row's "claude-foo". Repeating until no label
// repeats closes that.
//
// The loop terminates because each round replaces a repeated label with a
// strictly longer string (the full model id), and the number of distinct
// labels can only grow. A catalog of n rows admits at most n rounds.
func disambiguateLabels(rows []ModelRow) {
	for range rows {
		counts := make(map[string]int, len(rows))
		for _, row := range rows {
			counts[row.Label]++
		}

		changed := false
		for i := range rows {
			if counts[rows[i].Label] > 1 && rows[i].Label != rows[i].Model && !rows[i].keepLabel {
				rows[i].Label = rows[i].Model
				changed = true
			}
		}
		if !changed {
			return
		}
	}
}

// Option is one row of the picker: Label is what a person reads, Value is what
// a selection returns, and Description is optional text drawn beside the label.
//
// The picker is not model-specific. The model picker adapts its ModelRow list
// to options; the first-run sign-in menu passes its own.
type Option struct {
	Label       string
	Value       string
	Description string
}

// ErrNoOptions is returned by PickOption when there is nothing to choose from.
// An empty menu would render a list with nothing to select and no way to leave
// with a value.
var ErrNoOptions = errors.New("nothing to choose from")

// PickerMenu renders the interactive picker and returns the chosen value. It is
// a package variable so tests can drive a selection without a terminal, in the
// same way DefaultConfirmPrompt is.
var PickerMenu func(heading string, options []Option) (string, error)

// PickOption asks the operator to choose from options under a heading. It
// returns ErrNoOptions rather than opening an empty menu.
func PickOption(heading string, options []Option) (string, error) {
	if len(options) == 0 {
		return "", ErrNoOptions
	}
	menu := PickerMenu
	if menu == nil {
		menu = defaultPickerMenu
	}
	return menu(heading, options)
}

// modelOptions adapts picker rows to options: the label is what a person reads,
// the model id is the value a selection returns, and the description is drawn
// beside the label.
func modelOptions(rows []ModelRow) []Option {
	options := make([]Option, 0, len(rows))
	for _, row := range rows {
		options = append(options, Option{Label: row.Label, Value: row.Model, Description: row.Description})
	}
	return options
}

// pickerMaxVisible is how many models the picker shows at once. A display
// choice carried over from the huh picker, never sized against the chrome.
const pickerMaxVisible = 12

// pickerMenuHeight is the list frame's height in rows.
//
// The list reserves three rows besides the models: the title bar above them,
// and the help block below, whose default style pads a blank line above the
// help text. Every remaining row is a model, so the frame is the number of
// models to show, plus those three.
//
// A height below the chrome plus one model draws nothing useful, so that is
// the floor. The cap bounds the frame so the heading and the help line stay
// on screen for a tenant with dozens of models.
func pickerMenuHeight(rows int) int {
	// The title bar (1) plus the help block (2: top padding + text).
	const chrome = 3
	if rows < 1 {
		return chrome + 1
	}
	if rows > pickerMaxVisible {
		return pickerMaxVisible + chrome
	}
	return rows + chrome
}

// pickerItem is one selectable row in the list. bubbles/list identifies items
// by their FilterValue, which is the text a search matches against.
type pickerItem struct {
	label       string
	value       string
	description string
}

// FilterValue is what a typed search matches. It is the label, because that is
// what the operator reads on screen and would search for, while the value it
// resolves to may carry decoration the label drops.
func (i pickerItem) FilterValue() string { return i.label }

// Title is the row's display text.
func (i pickerItem) Title() string { return i.label }

// Description is empty, so bubbles reserves no second line per row, which
// would halve how many fit on screen. pickerDelegate draws the row's
// description on the label's own line.
func (i pickerItem) Description() string { return "" }

// pickerWidth is the menu's drawing width. The list renders its rows in a
// fixed-width column, so a value wide enough for a long model name keeps them
// on one line.
const pickerWidth = 80

// pickerCursor marks the selected row. A label can be long, so the marker
// is one cell wide and the row's text follows it.
const pickerCursor = "▸ "

// pickerSelectedColor is the brand green: oklch(55% 0.06 150), a muted sage.
// It is spelled as sRGB because lipgloss takes hex, and the OKLCH form it was
// chosen in is noted here so the next change can match it. It is exported so
// the first-run banner can colour the logo with the same value, rather than
// carrying a second copy that could drift.
const pickerSelectedColor = "#587C5F"

// BrandGreen is pickerSelectedColor for callers outside this package.
const BrandGreen = pickerSelectedColor

// selectedStyle is the selected row: the cursor and the label in the green
// above, bold as well so the row still stands out where colour is stripped.
func selectedStyle() lipgloss.Style {
	return lipgloss.NewStyle().Foreground(lipgloss.Color(pickerSelectedColor)).Bold(true)
}

// BrandLogoStyle colours a mark in the brand green, without the bold the picker
// row uses.
func BrandLogoStyle() lipgloss.Style {
	return lipgloss.NewStyle().Foreground(lipgloss.Color(pickerSelectedColor))
}

// pickerDelegate renders one option per line.
//
// bubbles' own delegate reserves a description line and a cell of spacing
// between rows, which made a 12-row frame show three options. One line per row
// with no spacing is what a list of short labels wants, and the page size
// follows from it: bubbles divides the frame's available height by
// Height()+Spacing(), so a height of 1 and no spacing fills the frame.
//
// labelWidth is the widest label, so every description starts in one column.
type pickerDelegate struct{ labelWidth int }

func (pickerDelegate) Height() int  { return 1 }
func (pickerDelegate) Spacing() int { return 0 }

func (pickerDelegate) Update(tea.Msg, *list.Model) tea.Cmd { return nil }

// Render draws a row with the cursor on the selected one.
//
// The cursor is an arrow rather than bubbles' left border, and it replaces the
// two leading spaces an unselected row gets, so every label starts in the same
// column whether or not it is selected.
func (d pickerDelegate) Render(w io.Writer, m list.Model, index int, item list.Item) {
	row, ok := item.(pickerItem)
	if !ok {
		return
	}

	label := row.label
	if m.Width() > 0 {
		label = ansi.Truncate(label, m.Width()-len(pickerCursor), "…")
	}

	prefix := "  "
	style := lipgloss.NewStyle()
	if index == m.Index() {
		prefix = pickerCursor
		style = selectedStyle()
	}
	line := style.Render(prefix + label)
	if row.description != "" {
		pad := strings.Repeat(" ", max(0, d.labelWidth-ansi.StringWidth(label))+2)
		line += pad + lipgloss.NewStyle().Faint(true).Render(row.description)
	}
	if m.Width() > 0 {
		line = ansi.Truncate(line, m.Width(), "…")
	}
	_, _ = fmt.Fprint(w, line)
}

// quitBinding is Esc and ctrl+c, the two ways out of the menu.
func quitBinding() key.Binding {
	return key.NewBinding(key.WithKeys("esc", "ctrl+c"), key.WithHelp("esc", "quit without saving"))
}

// pickerKeyMap is the list's keymap with only the bindings this menu uses.
//
// A zero Binding is disabled, so leaving one out removes it from the help line
// as well as from the keys the list reacts to. That matters here because the
// default map carries bindings for a general-purpose list: page jumps this
// twelve-row menu does not need, a bare `q` that would quit on a keystroke an
// operator might aim at a model name, and a `? more` hint for a help screen
// there is nothing more to show in.
func pickerKeyMap() list.KeyMap {
	return list.KeyMap{
		CursorUp:   key.NewBinding(key.WithKeys("up", "k"), key.WithHelp("↑/k", "up")),
		CursorDown: key.NewBinding(key.WithKeys("down", "j"), key.WithHelp("↓/j", "down")),
		Filter:     key.NewBinding(key.WithKeys("/"), key.WithHelp("/", "filter")),
		// While filtering, enter applies the filter and esc clears it.
		AcceptWhileFiltering: key.NewBinding(key.WithKeys("enter", "tab", "shift+tab"), key.WithHelp("enter", "apply")),
		CancelWhileFiltering: key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "clear filter")),
		Quit:                 quitBinding(),
	}
}

// pickerModel is the bubbletea program behind the menu.
//
// It exists because huh pins its viewport to the selected row on every
// keystroke (Select.updateViewportHeight sets YOffset = selected), so its list
// scrolls under the cursor instead of letting the cursor travel down a fixed
// frame. bubbles/list moves the cursor within a page and flips the page only
// when the cursor would leave it, which is the behaviour wanted here, and it
// brings the fuzzy filter with it.
type pickerModel struct {
	list    list.Model
	chosen  string
	aborted bool
	// canSave says the menu offers the save shortcut, and save says the
	// operator used it on the row that was chosen.
	canSave bool
	save    bool
}

// saveBinding is the shortcut that picks the highlighted row and asks for it
// to be kept as the default. ctrl+s works while filtering too, where a bare
// letter would be typed into the search.
func saveBinding() key.Binding {
	return key.NewBinding(key.WithKeys("ctrl+s"), key.WithHelp("ctrl+s", "save as default"))
}

func newPickerModel(heading string, options []Option) pickerModel {
	return newPickerModelSaving(heading, options, false)
}

// newPickerModelSaving is newPickerModel for a menu that may offer the save
// shortcut. Only the model picker does: the sign-in menu has no default to keep.
func newPickerModelSaving(heading string, options []Option, canSave bool) pickerModel {
	items := make([]list.Item, 0, len(options))
	for _, opt := range options {
		items = append(items, pickerItem{label: opt.Label, value: opt.Value, description: opt.Description})
	}
	// The column is capped, so one long label cannot push every other
	// row's description past the menu's width.
	labelWidth := 0
	for _, opt := range options {
		labelWidth = max(labelWidth, min(ansi.StringWidth(opt.Label), pickerWidth/2))
	}

	// pickerDelegate draws the row: the ▸ cursor, one line per row, and the
	// description in the column the label width caps. The tests below fail if
	// this menu ever takes the default delegate instead.
	l := list.New(items, pickerDelegate{labelWidth: labelWidth}, pickerWidth, pickerMenuHeight(len(items)))
	// The list draws the heading in its title bar. That row is reserved anyway
	// while filtering is available, so putting the heading there costs nothing
	// and the bar doubles as the filter input while searching.
	l.Title = heading
	l.Styles.Title = lipgloss.NewStyle().Bold(true)
	// The title bar's own padding is what pushed the first model down a line.
	l.Styles.TitleBar = lipgloss.NewStyle()
	// The status line repeats the item count and the pagination line draws dots
	// for a list this short; both spend rows the models could use.
	l.SetShowStatusBar(false)
	l.SetShowPagination(false)
	// The filter input replaces the title while searching, so it has to stay on.
	l.SetShowFilter(true)

	// The default help lists keys this menu does not offer (`q quit`, `→ next
	// page`, a `? more` hint) because those bindings exist even when they do
	// nothing here. Only the bindings that work are populated, so the one help
	// line names exactly the keys an operator can press.
	l.KeyMap = pickerKeyMap()
	// Re-derive which bindings are enabled. list.New sized the default map for
	// the list's filter state, and the swap replaced its bindings with fresh
	// ones that are all enabled, so without this the help line offers the
	// filtering keys before anything is typed. Every path that touches the
	// keymap afterwards (SetFilterState, filter edits) re-runs this itself.
	l.SetFilterState(list.Unfiltered)
	l.SetShowHelp(true)
	l.Help.Styles.ShortKey = lipgloss.NewStyle()
	l.Help.Styles.ShortDesc = lipgloss.NewStyle().Faint(true)
	l.Help.Styles.ShortSeparator = lipgloss.NewStyle().Faint(true)
	if canSave {
		l.AdditionalShortHelpKeys = func() []key.Binding { return []key.Binding{saveBinding()} }
	}

	return pickerModel{list: l, canSave: canSave}
}

func (m pickerModel) Init() tea.Cmd { return nil }

func (m pickerModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyMsg:
		// Esc clears an active filter before it quits. The keymap binds esc to
		// CancelWhileFiltering with the help text "clear filter", so quitting
		// here would contradict what the menu tells the operator, and a
		// mistyped search would cost the whole menu rather than the search.
		// Only once there is no filter to clear does esc mean quit.
		if m.list.FilterState() == list.Filtering && msg.String() == "esc" {
			var cmd tea.Cmd
			m.list, cmd = m.list.Update(msg)
			return m, cmd
		}

		switch {
		case key.Matches(msg, quitBinding()):
			m.aborted = true
			return m, tea.Quit
		case m.canSave && key.Matches(msg, saveBinding()):
			if item, ok := m.list.SelectedItem().(pickerItem); ok {
				m.chosen = item.value
				m.save = true
				return m, tea.Quit
			}
		case msg.String() == "enter":
			// Enter selects, but only when the list is not mid-search: while
			// filtering, the list's own keymap uses enter to apply the filter.
			if m.list.FilterState() != list.Filtering {
				if item, ok := m.list.SelectedItem().(pickerItem); ok {
					m.chosen = item.value
					return m, tea.Quit
				}
			}
		}
	}

	var cmd tea.Cmd
	m.list, cmd = m.list.Update(msg)
	return m, cmd
}

func (m pickerModel) View() string { return m.list.View() }

// defaultPickerMenu is the menu: a filterable list where typing narrows the
// rows and Enter selects.
func defaultPickerMenu(heading string, options []Option) (string, error) {
	sel, err := runPicker(heading, options, false)
	return sel.Model, err
}

// runPicker runs the menu and returns the row chosen, and whether the operator
// asked to keep it as the default.
//
// The program reads stdin and draws on stderr, so the launched harness's own
// stdout stays clean.
func runPicker(heading string, options []Option, canSave bool) (Selection, error) {
	p := tea.NewProgram(newPickerModelSaving(heading, options, canSave), tea.WithInput(os.Stdin), tea.WithOutput(os.Stderr))
	final, err := p.Run()
	if err != nil {
		return Selection{}, fmt.Errorf("picker: %w", err)
	}

	done, ok := final.(pickerModel)
	if !ok || done.aborted || done.chosen == "" {
		return Selection{}, ErrCancelled
	}
	return Selection{Model: done.chosen, Save: done.save}, nil
}

// modelPickerHeading is the model picker's title, drawn in the list's title bar.
const modelPickerHeading = "Select a model"

// defaultModelPickerMenu is the model picker: the default picker over the
// model rows, adapted to options, with the save shortcut on.
func defaultModelPickerMenu(rows []ModelRow) (Selection, error) {
	return runPicker(modelPickerHeading, modelOptions(rows), true)
}
