package main

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"path"
	"strings"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/authorization/armauthorization/v2"
	"github.com/google/uuid"
)

const (
	pimDuration  = "PT8H"
	pimAsTarget  = "asTarget()"
	pimExists    = "RoleAssignmentExists"
	pimNeedsMFA  = "RoleAssignmentRequestAcrsValidationFailed"
	pimTooLong   = "ExpirationRule"
	iconRoleOn   = ""
	iconRoleOff  = ""
	iconRoleMark = ""
	iconRoleWait = ""
	iconRoleBusy = ""
	iconRoleFail = ""
)

type roleState int

const (
	roleEligible roleState = iota
	roleActive
	rolePending
	roleProvisioning
	roleFailed
)

type roleRef struct {
	definition  string
	eligibility string
	scope       string
	state       roleState
	note        string
}

func (r roleRef) selectable() bool {
	return r.eligibility != "" && (r.state == roleEligible || r.state == roleFailed)
}

func roleIcon(state roleState, marked bool) string {
	switch state {
	case roleActive:
		return iconRoleOn
	case rolePending:
		return iconRoleWait
	case roleProvisioning:
		return iconRoleBusy
	case roleFailed:
		return iconRoleFail
	}
	if marked {
		return iconRoleMark
	}
	return iconRoleOff
}

func (az *azure) principalID(ctx context.Context) (string, error) {
	scope := cloud.AzurePublic.Services[cloud.ResourceManager].Audience + "/.default"
	tok, err := az.cred.GetToken(ctx, policy.TokenRequestOptions{Scopes: []string{scope}, EnableCAE: true})
	if err != nil {
		return "", err
	}
	return tokenOID(tok.Token)
}

func tokenOID(token string) (string, error) {
	parts := strings.Split(token, ".")
	if len(parts) < 2 {
		return "", errors.New("the Azure token can't be read")
	}
	payload, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return "", errors.New("the Azure token can't be read")
	}
	var claims struct {
		OID string `json:"oid"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil || claims.OID == "" {
		return "", errors.New("the Azure token has no oid claim")
	}
	return claims.OID, nil
}

func (az *azure) pimRoles(ctx context.Context, subs map[string]string) ([]item, error) {
	const at = ""
	eligible, err := armauthorization.NewRoleEligibilityScheduleInstancesClient(az.cred, armOptions())
	if err != nil {
		return nil, err
	}
	active, err := armauthorization.NewRoleAssignmentScheduleInstancesClient(az.cred, armOptions())
	if err != nil {
		return nil, err
	}
	items, err := collect(ctx, parallel(
		pagesOf(eligible.NewListForScopePager(at, &armauthorization.RoleEligibilityScheduleInstancesClientListForScopeOptions{Filter: to.Ptr(pimAsTarget)}),
			func(page armauthorization.RoleEligibilityScheduleInstancesClientListForScopeResponse) []item {
				return eligibleRoles(subs, page.Value)
			}),
		pagesOf(active.NewListForScopePager(at, &armauthorization.RoleAssignmentScheduleInstancesClientListForScopeOptions{Filter: to.Ptr(pimAsTarget)}),
			func(page armauthorization.RoleAssignmentScheduleInstancesClientListForScopeResponse) []item {
				return activeRoles(subs, page.Value)
			}),
	))
	if err != nil {
		return nil, err
	}
	return mergeRoles(items), nil
}

func roleLabel(scope string, subs map[string]string) string {
	id, err := arm.ParseResourceID(scope)
	if err != nil || id.SubscriptionID == "" {
		return scopeLabel(scope)
	}
	sub := cmp.Or(subs[strings.ToLower(id.SubscriptionID)], id.SubscriptionID)
	if label := scopeLabel(scope); label != "subscription" {
		return label + " · " + sub
	}
	return sub
}

func scopeLabel(scope string) string {
	id, err := arm.ParseResourceID(scope)
	if err != nil {
		return scope
	}
	var names []string
	for ; id != nil && id.ResourceType.String() != arm.SubscriptionResourceType.String(); id = id.Parent {
		if id.Name != "" {
			names = append(names, id.Name)
		}
	}
	if len(names) == 0 {
		return "subscription"
	}
	return strings.Join(names, " · ")
}

func roleName(p *armauthorization.ExpandedProperties) string {
	if p == nil || p.RoleDefinition == nil {
		return ""
	}
	return deref(p.RoleDefinition.DisplayName)
}

func eligibleRoles(subs map[string]string, values []*armauthorization.RoleEligibilityScheduleInstance) []item {
	var items []item
	for _, v := range values {
		if v == nil || v.Properties == nil {
			continue
		}
		p := v.Properties
		items = append(items, item{
			kind:  kindRole,
			title: roleName(p.ExpandedProperties),
			desc:  roleLabel(deref(p.Scope), subs),
			id:    strings.ToLower(deref(p.Scope) + "|" + deref(p.RoleDefinitionID)),
			role:  roleRef{definition: deref(p.RoleDefinitionID), eligibility: path.Base(deref(p.RoleEligibilityScheduleID)), scope: deref(p.Scope), state: roleEligible},
		})
	}
	return items
}

func activeRoles(subs map[string]string, values []*armauthorization.RoleAssignmentScheduleInstance) []item {
	var items []item
	for _, v := range values {
		if v == nil || v.Properties == nil {
			continue
		}
		p := v.Properties
		note := ""
		if p.EndDateTime != nil {
			note = "until " + p.EndDateTime.Local().Format(timeLayout)
		}
		items = append(items, item{
			kind:  kindRole,
			title: roleName(p.ExpandedProperties),
			desc:  roleLabel(deref(p.Scope), subs),
			id:    strings.ToLower(deref(p.Scope) + "|" + deref(p.RoleDefinitionID)),
			role:  roleRef{definition: deref(p.RoleDefinitionID), scope: deref(p.Scope), state: roleActive, note: note},
		})
	}
	return items
}

func mergeRoles(items []item) []item {
	byID := map[string]item{}
	var order []string
	for _, it := range items {
		prev, seen := byID[it.id]
		if !seen {
			order = append(order, it.id)
			byID[it.id] = it
			continue
		}
		if it.role.state == roleActive {
			it.role.eligibility = prev.role.eligibility
			byID[it.id] = it
		} else if prev.role.state == roleActive {
			prev.role.eligibility = it.role.eligibility
			byID[it.id] = prev
		}
	}
	out := make([]item, 0, len(order))
	for _, id := range order {
		out = append(out, byID[id])
	}
	return sortItems(out)
}

func (az *azure) activate(ctx context.Context, role item, justification string) (string, error) {
	principal, err := az.principalID(ctx)
	if err != nil {
		return "", err
	}
	client, err := armauthorization.NewRoleAssignmentScheduleRequestsClient(az.cred, armOptions())
	if err != nil {
		return "", err
	}
	resp, err := client.Create(ctx, role.role.scope, uuid.NewString(), armauthorization.RoleAssignmentScheduleRequest{
		Properties: &armauthorization.RoleAssignmentScheduleRequestProperties{
			PrincipalID:                     to.Ptr(principal),
			RoleDefinitionID:                to.Ptr(role.role.definition),
			LinkedRoleEligibilityScheduleID: to.Ptr(role.role.eligibility),
			RequestType:                     to.Ptr(armauthorization.RequestTypeSelfActivate),
			Justification:                   to.Ptr(justification),
			ScheduleInfo: &armauthorization.RoleAssignmentScheduleRequestPropertiesScheduleInfo{
				Expiration: &armauthorization.RoleAssignmentScheduleRequestPropertiesScheduleInfoExpiration{
					Type:     to.Ptr(armauthorization.TypeAfterDuration),
					Duration: to.Ptr(pimDuration),
				},
			},
		},
	}, nil)
	if err != nil {
		return "", err
	}
	if resp.Properties == nil {
		return "", nil
	}
	return string(deref(resp.Properties.Status)), nil
}

func activationResult(status string, err error) (roleState, string) {
	if err != nil {
		var re *azcore.ResponseError
		if errors.As(err, &re) {
			switch re.ErrorCode {
			case pimExists:
				return roleActive, "already active"
			case pimNeedsMFA:
				return roleFailed, "needs MFA: run 'az login' and restart"
			}
		}
		if strings.Contains(err.Error(), pimTooLong) {
			return roleFailed, "8h is longer than this role's policy allows"
		}
		return roleFailed, shortError(err)
	}
	switch armauthorization.Status(status) {
	case armauthorization.StatusProvisioned, armauthorization.StatusGranted:
		return roleActive, "activated for 8h"
	case armauthorization.StatusAccepted, armauthorization.StatusPendingEvaluation, armauthorization.StatusPendingProvisioning,
		armauthorization.StatusProvisioningStarted, armauthorization.StatusScheduleCreated:
		return roleProvisioning, "activating…"
	case armauthorization.StatusPendingApproval, armauthorization.StatusPendingApprovalProvisioning, armauthorization.StatusPendingAdminDecision:
		return rolePending, "waiting for approval"
	}
	return roleFailed, "request " + cmp.Or(status, "returned no status")
}
