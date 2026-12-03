package main

import "strings"

const (
	helpCrumb = "help"
	helpHint  = "? help"
)

const helpText = "# az9s\n\n" +
	"A terminal browser for Azure subscriptions. It uses your `az login` session and only reads from Azure, except when you activate a PIM role.\n\n" +
	"## Navigation\n\n" +
	"Every view is a level on a stack, shown in the breadcrumb at the top.\n\n" +
	"| Key | Action |\n|---|---|\n" +
	"| `enter`, double-click | open the selected item |\n" +
	"| `esc` | go back one level, clear a search, or cancel a running request |\n" +
	"| `↑`/`↓`, `k`/`j`, mouse wheel | move the cursor |\n" +
	"| `←`/`→`, `pgup`/`pgdown` | previous / next page |\n" +
	"| `g`/`G`, `home`/`end` | first / last item |\n" +
	"| `tab` | switch between subscriptions and favorites on the home screen |\n" +
	"| `?` | open or close this help |\n" +
	"| `q`, `ctrl+c` | quit |\n\n" +
	"Views you open are cached: going back and opening them again shows them at once and refreshes them in the background.\n\n" +
	"## Subscriptions and resources\n\n" +
	"The first level lists your subscriptions, plus **All resources** across every subscription. " +
	"Opening a subscription lists its resource groups; opening a resource group lists its resources. " +
	"The **All resources** row at the top of the resource groups lists every resource in the subscription, so you can search them all at once. " +
	"On a resource group, `o` opens it in the portal and `y` copies its ID.\n\n" +
	"| Key | Action |\n|---|---|\n" +
	"| `/` | fuzzy search; every word you type must appear in the name |\n" +
	"| `t` | filter by resource type |\n" +
	"| `T` | filter by tag (`key=value`) |\n" +
	"| `:` | open the command bar |\n" +
	"| `i` | show the resource's full JSON |\n" +
	"| `f` | favorite / unfavorite the resource |\n" +
	"| `o` | open in the Azure portal |\n" +
	"| `y` | copy the resource ID |\n" +
	"| `r` | reload subscriptions and resources |\n\n" +
	"`t` and `T` work in any list of resources and only cover that list. " +
	"The type and tag filters combine, and the list title shows the active ones. Choose **All types** or **All tags** to clear one.\n\n" +
	"## PIM roles\n\n" +
	"On a subscription, `p` opens a panel on the right with your PIM roles on that subscription: " +
	" active,  eligible,  selected,  activating,  waiting for approval,  failed. " +
	"Activation asks for a justification and lasts 8 hours.\n\n" +
	"| Key | Action |\n|---|---|\n" +
	"| `p` | open the PIM roles of the selected subscription |\n" +
	"| `tab` | switch between the subscriptions and the roles panel |\n" +
	"| `space` | select / unselect an eligible role |\n" +
	"| `a` | select / unselect every eligible role shown |\n" +
	"| `/` | search the roles |\n" +
	"| `enter` | activate the selected roles, or the one under the cursor |\n" +
	"| `r` | reload the roles |\n" +
	"| `esc` | clear the search or close the panel |\n\n" +
	"## Command bar\n\n" +
	"Press `:` and type a command. Suggestions appear as you type: `tab` accepts one, `enter` runs the command, `esc` cancels.\n\n" +
	"| Command | Action |\n|---|---|\n" +
	"| `:kv` | Key Vaults |\n" +
	"| `:sb` | Service Bus namespaces |\n" +
	"| `:eh` | Event Hubs namespaces |\n" +
	"| `:st` | storage accounts |\n" +
	"| `:app` | web apps |\n" +
	"| `:fav` | favorite resources |\n" +
	"| `:recent` | the 10 most recently opened resources |\n" +
	"| `:<provider/type>` | any resource type, e.g. `:microsoft.sql/servers` |\n" +
	"| `:all` | clear the type and tag filters |\n" +
	"| `:sub` | back to the subscription list |\n\n" +
	"Type commands open the **All resources** list of the current subscription, or the one across every subscription when run from the subscription list.\n\n" +
	"## Services\n\n" +
	"**Storage accounts**: browse containers, folders and blobs.\n\n" +
	"| Key | Action |\n|---|---|\n" +
	"| `enter`, `p` | preview a blob |\n" +
	"| `i` | blob properties |\n" +
	"| `d` | download a blob, folder or container into the current directory (asks for confirmation, `esc` stops it) |\n" +
	"| `y` | copy the blob URL |\n\n" +
	"**Key Vaults**: list secrets, masked.\n\n" +
	"| Key | Action |\n|---|---|\n" +
	"| `enter` | show the secret value |\n" +
	"| `v` | reveal / hide the value in the list |\n" +
	"| `y` | copy the value |\n\n" +
	"**Web apps**: list deployment slots; open a slot to see its app settings, with `v` to reveal and `y` to copy as for secrets.\n\n" +
	"**Service Bus and Event Hubs**: list queues, topics, topic subscriptions and event hubs. Open a queue, subscription or event hub to see its message chart.\n\n" +
	"**Any other resource**: `enter` shows its full JSON.\n\n" +
	"## Charts\n\n" +
	"| Key | Action |\n|---|---|\n" +
	"| `tab` | switch between the entity and time-range panels |\n" +
	"| `↑`/`↓`, mouse wheel, click | select an entity or time range |\n" +
	"| `←`/`→` | move the window earlier / later |\n" +
	"| `r` | refresh |\n\n" +
	"## Text views\n\n" +
	"Details, previews, secret values and this help open in a scrollable view.\n\n" +
	"| Key | Action |\n|---|---|\n" +
	"| `/` | search; `n`/`N` next / previous match |\n" +
	"| `w` | toggle line wrapping |\n" +
	"| `l` | toggle line numbers |\n" +
	"| `g`/`G` | top / bottom |\n\n" +
	"## Configuration\n\n" +
	"Run `az9s --theme` to list themes and `az9s --theme <name>` to set one. " +
	"Settings live in `~/.config/az9s/config.toml` (or `$XDG_CONFIG_HOME/az9s/config.toml`); `AZ9S_THEME` overrides the theme for one run. " +
	"Favorites and recent resource IDs are stored in `state.json` in the same directory.\n"

func (m model) hints() string {
	if len(m.stack) == 0 {
		return helpHint
	}
	top := m.top()
	it, selected := m.selected()
	var keys []string
	if p := top.pim; p != nil && p.focus {
		return strings.Join([]string{"tab subscriptions", "space select", "a select all", "/ search", "enter activate", "r reload", "esc close", helpHint}, " · ")
	}
	if len(m.stack) == 1 {
		if top.pim != nil {
			keys = append(keys, "tab roles")
		} else if m.homeFavorites {
			keys = append(keys, "tab subscriptions")
		} else {
			keys = append(keys, "tab favorites")
		}
	}
	switch {
	case top.detail != nil:
		keys = append(keys, "/ search", "w wrap", "l lines")
	case top.chart != nil:
		keys = append(keys, "tab panel", "←/→ earlier/later")
	default:
		if top.view == viewResources {
			keys = append(keys, "t type", "T tag")
		}
		switch {
		case selected && it.kind == kindBlob:
			keys = append(keys, "p preview", "i properties")
		case selected && it.kind == kindSubscription:
			keys = append(keys, "p PIM roles")
		case selected && it.kind.isResource():
			keys = append(keys, "i details")
		case selected && (it.kind == kindSecret || it.kind == kindSetting):
			keys = append(keys, "v reveal")
		}
		if selected && downloadable(it) {
			keys = append(keys, "d download")
		}
	}
	if selected && it.id != "" {
		keys = append(keys, "o portal")
	}
	if selected && it.kind.isResource() {
		if m.state.isFavorite(it.id) {
			keys = append(keys, "f unfavorite")
		} else {
			keys = append(keys, "f favorite")
		}
	}
	if selected {
		if hint := copyHint(m, it); hint != "" {
			keys = append(keys, hint)
		}
	}
	return strings.Join(append(keys, helpHint), " · ")
}

func copyHint(m model, it item) string {
	switch {
	case it.kind == kindSecret || it.kind == kindSetting:
		return "y copy value"
	case downloadable(it):
		return "y copy URL"
	}
	if text, _ := m.copyTarget(it); text != "" {
		return "y copy ID"
	}
	return ""
}

func (m model) toggleHelp(top *level) model {
	if top.crumb == helpCrumb {
		m.stack = m.stack[:len(m.stack)-1]
		return m
	}
	m.err, m.info = nil, ""
	return m.pushPager("az9s help", helpCrumb, "? or esc to close", highlight(m.st, helpText, "help.md", "", m.width), item{})
}
