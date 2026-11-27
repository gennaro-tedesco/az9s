package main

import (
	"cmp"
	"errors"
	"fmt"
	"image/color"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"charm.land/bubbles/v2/list"
	glamourstyles "charm.land/glamour/v2/styles"
	"charm.land/lipgloss/v2"
	"github.com/BurntSushi/toml"
	chromastyles "github.com/alecthomas/chroma/v2/styles"
)

type palette struct {
	Accent    string `toml:"accent"`
	AccentDim string `toml:"accent_dim"`
	Text      string `toml:"text"`
	Subtext   string `toml:"subtext"`
	Muted     string `toml:"muted"`
	TitleFG   string `toml:"title_fg"`
	TitleBG   string `toml:"title_bg"`
	Error     string `toml:"error"`
	Success   string `toml:"success"`
	Warning   string `toml:"warning"`
	Highlight string `toml:"highlight"`
	Selected  string `toml:"selected"`
	light     bool
	syntax    string
	markdown  string
	formatter string
}

type config struct {
	Theme    string            `toml:"theme"`
	Syntax   string            `toml:"syntax"`
	Markdown string            `toml:"markdown"`
	Colors   map[string]string `toml:"colors"`
}

const defaultTheme = "charm"

var themeOrder = []string{"charm", "ansi", "catppuccin-mocha", "catppuccin-latte", "dracula", "nord", "tokyo-night", "gruvbox-dark", "rose-pine", "solarized-dark"}

var themes = map[string]palette{
	"charm": {
		Accent: "#EE6FF8", AccentDim: "#AD58B4", Text: "#DDDDDD", Subtext: "#777777", Muted: "8",
		TitleFG: "230", TitleBG: "62", Error: "9", Success: "10", Warning: "11", Highlight: "238", Selected: "220",
		syntax: "monokai", markdown: "dark",
	},
	"ansi": {
		Accent: "13", AccentDim: "5", Text: "15", Subtext: "7", Muted: "8",
		TitleFG: "0", TitleBG: "4", Error: "9", Success: "10", Warning: "11", Highlight: "8", Selected: "3",
		syntax: "monokai", markdown: "dark", formatter: "terminal16",
	},
	"catppuccin-mocha": {
		Accent: "#cba6f7", AccentDim: "#b4befe", Text: "#cdd6f4", Subtext: "#a6adc8", Muted: "#6c7086",
		TitleFG: "#1e1e2e", TitleBG: "#cba6f7", Error: "#f38ba8", Success: "#a6e3a1", Warning: "#f9e2af", Highlight: "#45475a", Selected: "#f9e2af",
		syntax: "catppuccin-mocha", markdown: "dark",
	},
	"catppuccin-latte": {
		Accent: "#8839ef", AccentDim: "#7287fd", Text: "#4c4f69", Subtext: "#6c6f85", Muted: "#9ca0b0",
		TitleFG: "#eff1f5", TitleBG: "#8839ef", Error: "#d20f39", Success: "#40a02b", Warning: "#df8e1d", Highlight: "#bcc0cc", Selected: "#df8e1d",
		light: true, syntax: "catppuccin-latte", markdown: "light",
	},
	"dracula": {
		Accent: "#ff79c6", AccentDim: "#bd93f9", Text: "#f8f8f2", Subtext: "#bfbfbf", Muted: "#6272a4",
		TitleFG: "#282a36", TitleBG: "#bd93f9", Error: "#ff5555", Success: "#50fa7b", Warning: "#f1fa8c", Highlight: "#44475a", Selected: "#f1fa8c",
		syntax: "dracula", markdown: "dracula",
	},
	"nord": {
		Accent: "#88c0d0", AccentDim: "#81a1c1", Text: "#eceff4", Subtext: "#d8dee9", Muted: "#616e88",
		TitleFG: "#eceff4", TitleBG: "#5e81ac", Error: "#bf616a", Success: "#a3be8c", Warning: "#ebcb8b", Highlight: "#434c5e", Selected: "#ebcb8b",
		syntax: "nord", markdown: "dark",
	},
	"tokyo-night": {
		Accent: "#bb9af7", AccentDim: "#7aa2f7", Text: "#c0caf5", Subtext: "#a9b1d6", Muted: "#565f89",
		TitleFG: "#1a1b26", TitleBG: "#7aa2f7", Error: "#f7768e", Success: "#9ece6a", Warning: "#e0af68", Highlight: "#33467c", Selected: "#e0af68",
		syntax: "tokyonight-night", markdown: "tokyo-night",
	},
	"gruvbox-dark": {
		Accent: "#fabd2f", AccentDim: "#d79921", Text: "#ebdbb2", Subtext: "#bdae93", Muted: "#928374",
		TitleFG: "#ebdbb2", TitleBG: "#458588", Error: "#fb4934", Success: "#b8bb26", Warning: "#fe8019", Highlight: "#504945", Selected: "#fabd2f",
		syntax: "gruvbox", markdown: "dark",
	},
	"rose-pine": {
		Accent: "#ebbcba", AccentDim: "#c4a7e7", Text: "#e0def4", Subtext: "#908caa", Muted: "#6e6a86",
		TitleFG: "#191724", TitleBG: "#c4a7e7", Error: "#eb6f92", Success: "#9ccfd8", Warning: "#f6c177", Highlight: "#403d52", Selected: "#f6c177",
		syntax: "rose-pine", markdown: "dark",
	},
	"solarized-dark": {
		Accent: "#268bd2", AccentDim: "#2aa198", Text: "#93a1a1", Subtext: "#839496", Muted: "#586e75",
		TitleFG: "#fdf6e3", TitleBG: "#268bd2", Error: "#dc322f", Success: "#859900", Warning: "#b58900", Highlight: "#073642", Selected: "#b58900",
		syntax: "solarized-dark", markdown: "dark",
	},
}

type styles struct {
	palette
	err   lipgloss.Style
	info  lipgloss.Style
	warn  lipgloss.Style
	muted lipgloss.Style
	title lipgloss.Style
	crumb lipgloss.Style
}

func newStyles(p palette) styles {
	return styles{
		palette: p,
		err:     lipgloss.NewStyle().Foreground(col(p.Error)),
		info:    lipgloss.NewStyle().Foreground(col(p.Success)),
		warn:    lipgloss.NewStyle().Foreground(col(p.Warning)).Bold(true),
		muted:   lipgloss.NewStyle().Foreground(col(p.Muted)),
		title:   lipgloss.NewStyle().Bold(true).Foreground(col(p.TitleFG)).Background(col(p.TitleBG)).Padding(0, 1),
		crumb:   lipgloss.NewStyle().Foreground(col(p.Muted)).Padding(0, 1),
	}
}

func col(s string) color.Color { return lipgloss.Color(s) }

func configPath() (string, error) {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "az9s", "config.toml"), nil
}

func loadConfig() (config, string, error) {
	var cfg config
	path, err := configPath()
	if err != nil {
		return cfg, "", err
	}
	if _, err := toml.DecodeFile(path, &cfg); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return cfg, path, fmt.Errorf("%s: %w", path, err)
	}
	return cfg, path, nil
}

func resolveTheme(cfg config) (palette, string, error) {
	name := cmp.Or(os.Getenv("AZ9S_THEME"), cfg.Theme, defaultTheme)
	p, ok := themes[name]
	if !ok {
		return p, name, fmt.Errorf("unknown theme %q, run 'az9s --theme' to list themes", name)
	}
	if cfg.Syntax != "" {
		if _, ok := chromastyles.Registry[cfg.Syntax]; !ok {
			return p, name, fmt.Errorf("unknown syntax style %q, run 'az9s --theme' to list styles", cfg.Syntax)
		}
		p.syntax = cfg.Syntax
	}
	if cfg.Markdown != "" {
		if _, ok := glamourstyles.DefaultStyles[cfg.Markdown]; !ok {
			return p, name, fmt.Errorf("unknown markdown style %q, run 'az9s --theme' to list styles", cfg.Markdown)
		}
		p.markdown = cfg.Markdown
	}
	fields := map[string]*string{
		"accent": &p.Accent, "accent_dim": &p.AccentDim, "text": &p.Text, "subtext": &p.Subtext, "muted": &p.Muted,
		"title_fg": &p.TitleFG, "title_bg": &p.TitleBG, "error": &p.Error, "success": &p.Success, "warning": &p.Warning,
		"highlight": &p.Highlight, "selected": &p.Selected,
	}
	for key, value := range cfg.Colors {
		field, ok := fields[key]
		if !ok {
			return p, name, fmt.Errorf("unknown color %q in [colors], valid keys: %s", key, strings.Join(slices.Sorted(maps.Keys(fields)), ", "))
		}
		*field = value
	}
	return p, name, nil
}

func styleList(st styles, l *list.Model, d *list.DefaultDelegate) {
	p := st.palette
	s := list.NewDefaultItemStyles(!p.light)
	s.NormalTitle = s.NormalTitle.Foreground(col(p.Text))
	s.NormalDesc = s.NormalDesc.Foreground(col(p.Subtext))
	s.SelectedTitle = s.SelectedTitle.Foreground(col(p.Accent)).BorderForeground(col(p.Accent))
	s.SelectedDesc = s.SelectedDesc.Foreground(col(p.AccentDim)).BorderForeground(col(p.Accent))
	s.DimmedTitle = s.DimmedTitle.Foreground(col(p.Muted))
	s.DimmedDesc = s.DimmedDesc.Foreground(col(p.Muted))
	s.FilterMatch = lipgloss.NewStyle().Underline(true).Foreground(col(p.Warning))
	d.Styles = s
	ls := list.DefaultStyles(!p.light)
	ls.Title = ls.Title.Foreground(col(p.TitleFG)).Background(col(p.TitleBG))
	ls.Spinner = ls.Spinner.Foreground(col(p.Accent))
	ls.StatusBar = ls.StatusBar.Foreground(col(p.Muted))
	ls.StatusEmpty = ls.StatusEmpty.Foreground(col(p.Muted))
	ls.StatusBarActiveFilter = ls.StatusBarActiveFilter.Foreground(col(p.Text))
	ls.StatusBarFilterCount = ls.StatusBarFilterCount.Foreground(col(p.Muted))
	ls.NoItems = ls.NoItems.Foreground(col(p.Muted))
	ls.ActivePaginationDot = ls.ActivePaginationDot.Foreground(col(p.Accent))
	ls.InactivePaginationDot = ls.InactivePaginationDot.Foreground(col(p.Muted))
	ls.DefaultFilterCharacterMatch = ls.DefaultFilterCharacterMatch.Foreground(col(p.Warning))
	ls.Filter.Focused.Prompt = ls.Filter.Focused.Prompt.Foreground(col(p.Accent))
	ls.Filter.Blurred.Prompt = ls.Filter.Blurred.Prompt.Foreground(col(p.Accent))
	ls.Filter.Cursor.Color = col(p.Accent)
	l.Styles = ls
	l.FilterInput.SetStyles(ls.Filter)
	l.Help.Styles.ShortKey = l.Help.Styles.ShortKey.Foreground(col(p.Subtext))
	l.Help.Styles.ShortDesc = l.Help.Styles.ShortDesc.Foreground(col(p.Muted))
	l.Help.Styles.ShortSeparator = l.Help.Styles.ShortSeparator.Foreground(col(p.Muted))
	l.Help.Styles.FullKey = l.Help.Styles.FullKey.Foreground(col(p.Subtext))
	l.Help.Styles.FullDesc = l.Help.Styles.FullDesc.Foreground(col(p.Muted))
	l.Help.Styles.FullSeparator = l.Help.Styles.FullSeparator.Foreground(col(p.Muted))
}

func swatch(p palette) string {
	var b strings.Builder
	for _, c := range []string{p.Accent, p.AccentDim, p.Text, p.Subtext, p.Muted, p.TitleBG, p.Success, p.Warning, p.Error} {
		b.WriteString(lipgloss.NewStyle().Foreground(col(c)).Render("██"))
	}
	return b.String()
}

func listThemes() error {
	cfg, path, err := loadConfig()
	if err != nil {
		return err
	}
	current := cmp.Or(os.Getenv("AZ9S_THEME"), cfg.Theme, defaultTheme)
	muted := lipgloss.NewStyle().Foreground(col("8"))
	lipgloss.Println("Themes:")
	for _, name := range themeOrder {
		p := themes[name]
		marker := "  "
		if name == current {
			marker = lipgloss.NewStyle().Foreground(col(p.Accent)).Render("● ")
		}
		lipgloss.Println(fmt.Sprintf("  %s%-18s %s  %s", marker, name, swatch(p), muted.Render("syntax: "+p.syntax+" · markdown: "+p.markdown)))
	}
	lipgloss.Println()
	lipgloss.Println("Syntax styles (config key 'syntax'):")
	lipgloss.Println(muted.PaddingLeft(2).Render(wrapNames(chromastyles.Names(), 96)))
	lipgloss.Println()
	lipgloss.Println("Markdown styles (config key 'markdown'):")
	lipgloss.Println(muted.PaddingLeft(2).Render(strings.Join(slices.Sorted(maps.Keys(glamourstyles.DefaultStyles)), ", ")))
	lipgloss.Println()
	lipgloss.Println("Colour overrides (config table [colors], hex like \"#cba6f7\" or ANSI 0-255):")
	lipgloss.Println(muted.PaddingLeft(2).Render("accent, accent_dim, text, subtext, muted, title_fg, title_bg, error, success, warning, highlight, selected"))
	lipgloss.Println()
	lipgloss.Println(muted.Render("config: " + path))
	lipgloss.Println(muted.Render("set a theme: az9s --theme <name>   ·   one run only: AZ9S_THEME=<name> az9s"))
	return nil
}

func wrapNames(names []string, width int) string {
	var lines []string
	line := ""
	for _, n := range names {
		if line != "" && len(line)+len(n)+2 > width {
			lines = append(lines, line+",")
			line = ""
		}
		if line != "" {
			line += ", "
		}
		line += n
	}
	return strings.Join(append(lines, line), "\n")
}

var themeLine = regexp.MustCompile(`(?m)^[ \t]*theme[ \t]*=.*$`)

func setTheme(name string) error {
	if _, ok := themes[name]; !ok {
		return fmt.Errorf("unknown theme %q, available: %s", name, strings.Join(themeOrder, ", "))
	}
	path, err := configPath()
	if err != nil {
		return err
	}
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	line := fmt.Sprintf("theme = %q", name)
	content := line + "\n" + string(data)
	if themeLine.Match(data) {
		content = themeLine.ReplaceAllString(string(data), line)
	}
	var check config
	if _, err := toml.Decode(content, &check); err != nil {
		return fmt.Errorf("%s would become invalid TOML: %w", path, err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		return err
	}
	lipgloss.Println(fmt.Sprintf("theme set to %s %s (%s)", name, swatch(themes[name]), path))
	if env := os.Getenv("AZ9S_THEME"); env != "" && env != name {
		lipgloss.Println(fmt.Sprintf("note: AZ9S_THEME=%s is set in this shell and overrides the config file", env))
	}
	return nil
}
