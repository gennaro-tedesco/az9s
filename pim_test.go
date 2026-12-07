package main

import (
	"encoding/base64"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/authorization/armauthorization/v2"
	"github.com/charmbracelet/x/ansi"
)

func fakeToken(payload string) string {
	return "e30." + base64.RawURLEncoding.EncodeToString([]byte(payload)) + ".sig"
}

func TestTokenOID(t *testing.T) {
	cases := []struct {
		token string
		want  string
		ok    bool
	}{
		{fakeToken(`{"oid":"user-1"}`), "user-1", true},
		{fakeToken(`{"sub":"x"}`), "", false},
		{"not-a-token", "", false},
		{"a.!!!.c", "", false},
	}
	for _, c := range cases {
		got, err := tokenOID(c.token)
		if got != c.want || (err == nil) != c.ok {
			t.Errorf("tokenOID(%q) = %q, %v; want %q, ok=%v", c.token, got, err, c.want, c.ok)
		}
	}
}

func roleProps(name string) *armauthorization.ExpandedProperties {
	return &armauthorization.ExpandedProperties{RoleDefinition: &armauthorization.ExpandedPropertiesRoleDefinition{DisplayName: to.Ptr(name)}}
}

func eligibility(scope, def, name, schedule string) *armauthorization.RoleEligibilityScheduleInstance {
	return &armauthorization.RoleEligibilityScheduleInstance{Properties: &armauthorization.RoleEligibilityScheduleInstanceProperties{
		Scope: to.Ptr(scope), RoleDefinitionID: to.Ptr(def), RoleEligibilityScheduleID: to.Ptr(schedule), ExpandedProperties: roleProps(name),
	}}
}

func assignment(scope, def, name string, end *time.Time) *armauthorization.RoleAssignmentScheduleInstance {
	return &armauthorization.RoleAssignmentScheduleInstance{Properties: &armauthorization.RoleAssignmentScheduleInstanceProperties{
		Scope: to.Ptr(scope), RoleDefinitionID: to.Ptr(def), EndDateTime: end, ExpandedProperties: roleProps(name),
	}}
}

func TestPimRolesKeepAllScopesAndMerge(t *testing.T) {
	subs := map[string]string{"s1": "sub one"}
	scope := "/subscriptions/s1"
	rg := scope + "/resourceGroups/rg"
	vault1 := rg + "/providers/Microsoft.KeyVault/vaults/coba-weu-prodvault"
	vault2 := rg + "/providers/Microsoft.KeyVault/vaults/finlink-prodvaultweu"
	end := time.Date(2026, 12, 3, 18, 0, 0, 0, time.UTC)
	eligible := eligibleRoles(subs, []*armauthorization.RoleEligibilityScheduleInstance{
		eligibility(scope, "/def/reader", "Reader", scope+"/providers/Microsoft.Authorization/roleEligibilitySchedules/e-reader"),
		eligibility("/SUBSCRIPTIONS/S1", "/def/contrib", "Contributor", "x/e-contrib"),
		eligibility(rg, "/def/owner", "Owner", "x/e-owner"),
		eligibility(vault1, "/def/kvsu", "Key Vault Secrets User", "x/e-kv1"),
		eligibility(vault2, "/def/kvsu", "Key Vault Secrets User", "x/e-kv2"),
		eligibility("/providers/Microsoft.Management/managementGroups/mg", "/def/admin", "Admin", "x/e-admin"),
		eligibility("/subscriptions/s10", "/def/reader", "Reader", "x/e-other"),
	})
	active := activeRoles(subs, []*armauthorization.RoleAssignmentScheduleInstance{
		assignment(scope, "/def/contrib", "Contributor", &end),
		assignment(scope, "/def/billing", "Billing Reader", nil),
		assignment(rg, "/def/owner", "Owner", nil),
		assignment("/subscriptions/s10", "/def/billing", "Billing Reader", nil),
	})
	got := mergeRoles(append(eligible, active...))
	want := []struct {
		title, eligibility, scope, definition string
		state                                 roleState
		selectable                            bool
	}{
		{"Admin", "e-admin", "/providers/Microsoft.Management/managementGroups/mg", "/def/admin", roleEligible, true},
		{"Billing Reader", "", scope, "/def/billing", roleActive, false},
		{"Billing Reader", "", "/subscriptions/s10", "/def/billing", roleActive, false},
		{"Contributor", "e-contrib", scope, "/def/contrib", roleActive, false},
		{"Key Vault Secrets User", "e-kv1", vault1, "/def/kvsu", roleEligible, true},
		{"Key Vault Secrets User", "e-kv2", vault2, "/def/kvsu", roleEligible, true},
		{"Owner", "e-owner", rg, "/def/owner", roleActive, false},
		{"Reader", "e-reader", scope, "/def/reader", roleEligible, true},
		{"Reader", "e-other", "/subscriptions/s10", "/def/reader", roleEligible, true},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d roles %v, want %d", len(got), titles(got), len(want))
	}
	for i, w := range want {
		g := got[i]
		if g.title != w.title || g.role.eligibility != w.eligibility || !strings.EqualFold(g.role.scope, w.scope) || g.role.definition != w.definition ||
			g.role.state != w.state || g.role.selectable() != w.selectable || g.kind != kindRole {
			t.Errorf("role %d = %+v, want %+v", i, g, w)
		}
	}
	if got[1].desc != "sub one" || got[2].desc != "s10" {
		t.Errorf("subscription label = %q, unknown subscription label = %q", got[1].desc, got[2].desc)
	}
	if got[3].desc != "sub one" || got[3].role.note != "until "+end.Local().Format(timeLayout) {
		t.Errorf("timed role desc = %q, note = %q", got[3].desc, got[3].role.note)
	}
}

func TestScopeLabel(t *testing.T) {
	cases := map[string]string{
		"/subscriptions/s1":                   "subscription",
		"/subscriptions/s1/resourceGroups/rg": "rg",
		"/subscriptions/s1/resourceGroups/rg/providers/Microsoft.KeyVault/vaults/kv/secrets/elk": "elk · kv · rg",
		"/providers/Microsoft.Management/managementGroups/mg":                                    "mg",
		"": "",
	}
	for scope, want := range cases {
		if got := scopeLabel(scope); got != want {
			t.Errorf("scopeLabel(%q) = %q, want %q", scope, got, want)
		}
	}
}

func TestActivationResult(t *testing.T) {
	cases := []struct {
		status string
		err    error
		want   roleState
	}{
		{"Provisioned", nil, roleActive},
		{"Granted", nil, roleActive},
		{"Accepted", nil, roleProvisioning},
		{"ScheduleCreated", nil, roleProvisioning},
		{"PendingApproval", nil, rolePending},
		{"PendingAdminDecision", nil, rolePending},
		{"Denied", nil, roleFailed},
		{"", nil, roleFailed},
		{"", &azcore.ResponseError{StatusCode: 400, ErrorCode: pimExists}, roleActive},
		{"", &azcore.ResponseError{StatusCode: 400, ErrorCode: pimNeedsMFA}, roleFailed},
		{"", errors.New("400 RoleAssignmentRequestPolicyValidationFailed: ExpirationRule"), roleFailed},
	}
	for _, c := range cases {
		got, note := activationResult(c.status, c.err)
		if got != c.want || note == "" {
			t.Errorf("activationResult(%q, %v) = %v, %q; want %v with a note", c.status, c.err, got, note, c.want)
		}
	}
}

func TestRoleIcon(t *testing.T) {
	cases := []struct {
		state  roleState
		marked bool
		want   string
	}{
		{roleEligible, false, iconRoleOff},
		{roleEligible, true, iconRoleMark},
		{roleActive, false, iconRoleOn},
		{rolePending, false, iconRoleWait},
		{roleProvisioning, false, iconRoleBusy},
		{roleFailed, false, iconRoleFail},
	}
	for _, c := range cases {
		if got := roleIcon(c.state, c.marked); got != c.want {
			t.Errorf("roleIcon(%v, %v) = %q, want %q", c.state, c.marked, got, c.want)
		}
	}
}

func rolesArrived(m model, items []item, keep bool) model {
	next, _ := m.Update(pimRolesMsg{items: items, keep: keep})
	return next.(model)
}

func testPanel() *pimPanel {
	m := model{st: newStyles(themes[defaultTheme]), counts: map[string]string{}, revealed: map[string]string{}, width: 80, height: 24}
	p := &pimPanel{marked: map[string]bool{}, list: m.newList(nil, "")}
	p.roles = []item{
		{kind: kindRole, title: "Contributor", id: "/def/contrib", role: roleRef{eligibility: "e1", state: roleEligible}},
		{kind: kindRole, title: "Owner", id: "/def/owner", role: roleRef{state: roleActive}},
		{kind: kindRole, title: "Reader", id: "/def/reader", role: roleRef{eligibility: "e2", state: roleFailed}},
	}
	p.render()
	return p
}

func TestPimPanelKeys(t *testing.T) {
	m := homeModel()
	m.top().list.Select(1)
	m = press(m, 'p')
	p := m.homePim()
	if p == nil || !p.focus {
		t.Fatalf("p did not open a focused panel: %+v", p)
	}
	if main, panel := m.homeWidths(); main+pimGutter+panel != m.width || panel == 0 {
		t.Errorf("widths = %d + %d, want them to fill %d", main, panel, m.width)
	}
	m = rolesArrived(m, testPanel().roles, false)
	if p = m.homePim(); p.loading || len(p.list.Items()) != 3 {
		t.Fatalf("roles not loaded: loading=%v items=%d", p.loading, len(p.list.Items()))
	}
	m = press(m, tea.KeyTab)
	if m.homePim().focus {
		t.Fatal("tab did not move focus to the subscriptions")
	}
	m = press(m, tea.KeyTab)
	m = press(m, tea.KeySpace)
	if !m.homePim().marked["/def/contrib"] {
		t.Fatalf("space did not mark the role under the cursor: %v", m.homePim().marked)
	}
	m = press(m, tea.KeyEnter)
	if m.cmdline == nil || m.submit == nil {
		t.Fatal("enter did not open the justification prompt")
	}
	m = press(m, tea.KeyEnter)
	if m.homePim().roles[0].role.state != roleEligible || m.info == "" {
		t.Errorf("an empty justification must be refused: state=%v info=%q", m.homePim().roles[0].role.state, m.info)
	}
	m = press(m, tea.KeyEnter)
	for _, r := range "ticket 42" {
		next, _ := m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
		m = next.(model)
	}
	next, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(model)
	if cmd == nil || m.homePim().roles[0].role.state != roleProvisioning || len(m.homePim().marked) != 0 {
		t.Fatalf("activation did not start: state=%v marked=%v", m.homePim().roles[0].role.state, m.homePim().marked)
	}
	next, _ = m.Update(pimActivatedMsg{ids: []string{"/def/contrib"}, states: []roleState{rolePending}, notes: []string{"waiting for approval"}})
	m = next.(model)
	if r := m.homePim().roles[0]; r.role.state != rolePending || r.role.note != "waiting for approval" {
		t.Errorf("activation result not applied: %+v", r)
	}
	m = rolesArrived(m, testPanel().roles, true)
	if r := m.homePim().roles[0]; r.role.state != rolePending {
		t.Errorf("reload after activation lost the pending state: %+v", r)
	}
	m = press(m, tea.KeyEscape)
	if m.homePim() != nil {
		t.Error("esc did not close the panel")
	}
	if main, _ := m.homeWidths(); main != m.width {
		t.Errorf("main list width after close = %d, want %d", main, m.width)
	}
}

func TestPimPanelShowsSpinnerWhileLoading(t *testing.T) {
	m := homeModel()
	m.top().list.Select(1)
	m = press(m, 'p')
	if !m.busy() || !strings.Contains(ansi.Strip(m.View().Content), "loading PIM roles…") {
		t.Fatalf("no loading state while roles load:\n%s", ansi.Strip(m.View().Content))
	}
	if !strings.Contains(m.View().Content, m.spinner.View()) {
		t.Fatal("spinner not shown in the panel")
	}
	m = rolesArrived(m, testPanel().roles, false)
	if m.busy() || strings.Contains(ansi.Strip(m.View().Content), "loading PIM roles") {
		t.Fatal("loading state kept after the roles arrived")
	}
	m = press(m, 'r')
	if !m.busy() || !strings.Contains(ansi.Strip(m.View().Content), "Contributor") {
		t.Fatal("reload must spin while keeping the current roles")
	}
}

func TestPimFocusLineShowsActivePane(t *testing.T) {
	m := homeModel()
	m.top().list.Select(1)
	m = press(m, 'p')
	main, panel := m.homeWidths()
	focusLine := func(m model) string {
		lines := strings.Split(ansi.Strip(m.View().Content), "\n")
		return lines[len(lines)-2]
	}
	if got, want := focusLine(m), strings.Repeat(" ", main+pimGutter)+strings.Repeat("─", panel); got != want {
		t.Fatalf("focus line = %q, want the panel highlighted", got)
	}
	m = press(m, tea.KeyTab)
	if got, want := focusLine(m), strings.Repeat("─", main)+strings.Repeat(" ", pimGutter+panel); got != want {
		t.Fatalf("focus line = %q, want the subscriptions highlighted", got)
	}
	view := ansi.Strip(m.View().Content)
	if strings.ContainsAny(view, "╭╮╰╯") {
		t.Error("panel border still rendered")
	}
	if got := len(strings.Split(view, "\n")); got != m.height {
		t.Errorf("view has %d lines, want %d", got, m.height)
	}
	m = press(m, tea.KeyEscape)
	if strings.Contains(ansi.Strip(m.View().Content), "─") {
		t.Error("focus line still shown after closing the panel")
	}
}

func TestPimPanelTogglesAndHidesGroupCounts(t *testing.T) {
	m := homeModel()
	m.top().list.Select(1)
	right := func(m model) string { return m.top().list.SelectedItem().(item).right }
	if right(m) == "" {
		t.Fatal("subscription row has no resource group count before the panel opens")
	}
	m = press(m, 'p')
	if m.homePim() == nil || right(m) != "" {
		t.Fatalf("panel open: pim=%v right=%q, want the count hidden", m.homePim() != nil, right(m))
	}
	if strings.Contains(ansi.Strip(m.View().Content), "resource groups") {
		t.Fatal("resource group count still rendered with the panel open")
	}
	m = press(m, 'p')
	if m.homePim() != nil || right(m) == "" || m.top().list.Index() != 1 {
		t.Fatalf("p in the panel did not close it and restore the count: pim=%v right=%q index=%d", m.homePim() != nil, right(m), m.top().list.Index())
	}
	m = press(m, 'p')
	m = press(m, tea.KeyTab)
	m = press(m, 'p')
	if m.homePim() != nil {
		t.Fatal("p on the open subscription from the list did not close the panel")
	}
}

func TestPimPanelSelection(t *testing.T) {
	p := testPanel()
	p.toggleAll()
	if !p.marked["/def/contrib"] || !p.marked["/def/reader"] || p.marked["/def/owner"] {
		t.Fatalf("select all marked %v", p.marked)
	}
	if got := titles(p.targets()); len(got) != 2 {
		t.Errorf("targets = %v, want Contributor and Reader", got)
	}
	p.toggleAll()
	if len(p.marked) != 0 {
		t.Errorf("second select all left %v", p.marked)
	}
	p.list.Select(1)
	p.toggleCurrent()
	if len(p.marked) != 0 || len(p.targets()) != 0 {
		t.Errorf("an active role must not be selectable: %v", p.marked)
	}
	p.list.Select(0)
	if got := titles(p.targets()); len(got) != 1 || got[0] != "Contributor" {
		t.Errorf("targets without marks = %v, want the role under the cursor", got)
	}
}

func settleCmd(m model, cmd tea.Cmd) model {
	if cmd == nil {
		return m
	}
	done := make(chan tea.Msg, 1)
	go func() { done <- cmd() }()
	select {
	case msg := <-done:
		if batch, ok := msg.(tea.BatchMsg); ok {
			for _, c := range batch {
				m = settleCmd(m, c)
			}
			return m
		}
		if msg == nil {
			return m
		}
		next, more := m.Update(msg)
		return settleCmd(next.(model), more)
	case <-time.After(50 * time.Millisecond):
		return m
	}
}

func TestPimSearchMatchesNameAndScope(t *testing.T) {
	m := homeModel()
	m.top().list.Select(1)
	m = press(m, 'p')
	subs := map[string]string{"s1": "alpha", "s2": "beta"}
	rg := "/subscriptions/s1/resourceGroups/aictx-rg"
	role := func(id, title, scope string) item {
		return item{kind: kindRole, title: title, id: id, desc: roleLabel(scope, subs), role: roleRef{scope: scope}}
	}
	m = rolesArrived(m, []item{
		role("a", "Reader", "/subscriptions/s1"),
		role("b", "Reader", rg),
		role("c", "Key Vault Secrets User", rg+"/providers/Microsoft.KeyVault/vaults/kv"),
		role("d", "Reader", "/subscriptions/s2"),
	}, false)
	for _, c := range []struct {
		term string
		want []string
	}{
		{"reader", []string{"a", "b", "d"}},
		{"beta", []string{"d"}},
		{"alpha reader", []string{"a", "b"}},
		{"aictx", []string{"b", "c"}},
		{"reader aictx", []string{"b"}},
	} {
		m = press(m, '/')
		for _, r := range c.term {
			next, cmd := m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
			m = settleCmd(next.(model), cmd)
		}
		var got []string
		for _, li := range m.homePim().list.VisibleItems() {
			got = append(got, li.(item).id)
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("search %q = %v, want %v", c.term, got, c.want)
		}
		m = press(m, tea.KeyEscape)
	}
}

func TestPimRowShowsNoteNextToName(t *testing.T) {
	p := testPanel()
	p.list.SetSize(60, 20)
	p.roles[1].role.note = "until 2026-12-07 19:01"
	p.roles[1].desc = scopeLabel("/subscriptions/s1/resourceGroups/rg/providers/Microsoft.KeyVault/vaults/kv")
	p.render()
	lines := strings.Split(ansi.Strip(p.list.View()), "\n")
	for i, l := range lines {
		if strings.Contains(l, "Owner") {
			if !strings.Contains(l, "Owner (until 2026-12-07 19:01)") || !strings.Contains(lines[i+1], "kv · rg") {
				t.Errorf("row = %q / %q", l, lines[i+1])
			}
			return
		}
	}
	t.Fatalf("Owner row not rendered:\n%s", strings.Join(lines, "\n"))
}

func TestPimFilterAcceptsPaste(t *testing.T) {
	m := homeModel()
	m.top().list.Select(1)
	m = press(m, 'p')
	m = rolesArrived(m, testPanel().roles, false)
	m = press(m, '/')
	next, _ := m.Update(tea.PasteMsg{Content: "Owner"})
	m = next.(model)
	if got := m.homePim().list.FilterInput.Value(); got != "Owner" {
		t.Errorf("pasted text in the PIM filter = %q, want %q", got, "Owner")
	}
	if got := m.top().list.FilterInput.Value(); got != "" {
		t.Errorf("paste leaked into the main list filter: %q", got)
	}
}
