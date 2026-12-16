package main

import (
	"encoding/json"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/security/keyvault/azkeys"
)

func TestKeyJSONMatchesAzureCLI(t *testing.T) {
	for name, tc := range map[string]struct{ response, want string }{
		"rsa": {`{"key":{"kid":"https://kv.vault.azure.net/keys/rsa/abc","kty":"RSA","key_ops":["encrypt","sign"],"n":"-_-_","e":"AQAB"},"attributes":{"enabled":true,"created":1700000000,"updated":1700000001,"exp":1800000000,"recoverableDays":90,"recoveryLevel":"Recoverable","exportable":false,"hsmPlatform":"2"},"tags":{"Team_name":"pay<&>"}}`, `{
  "attributes": {
    "created": "2023-11-14T22:13:20+00:00",
    "enabled": true,
    "expires": "2027-01-15T08:00:00+00:00",
    "exportable": false,
    "hsmPlatform": "2",
    "keySize": null,
    "notBefore": null,
    "recoverableDays": 90,
    "recoveryLevel": "Recoverable",
    "updated": "2023-11-14T22:13:21+00:00"
  },
  "key": {
    "crv": null,
    "d": null,
    "dp": null,
    "dq": null,
    "e": "AQAB",
    "k": null,
    "keyOps": [
      "encrypt",
      "sign"
    ],
    "kid": "https://kv.vault.azure.net/keys/rsa/abc",
    "kty": "RSA",
    "n": "+/+/",
    "p": null,
    "q": null,
    "qi": null,
    "t": null,
    "x": null,
    "y": null
  },
  "managed": null,
  "releasePolicy": null,
  "tags": {
    "Team_name": "pay<&>"
  }
}`},
		"ec": {`{"key":{"kid":"https://kv.vault.azure.net/keys/ec/abc","kty":"EC","key_ops":["sign"],"crv":"P-256","x":"-_8","y":"AQ"},"attributes":{"enabled":false,"created":1700000000,"updated":1700000001,"nbf":1700000000},"managed":true,"release_policy":{"contentType":"application/json; charset=utf-8","data":"eyJhIjoxfQ","immutable":false}}`, `{
  "attributes": {
    "created": "2023-11-14T22:13:20+00:00",
    "enabled": false,
    "expires": null,
    "exportable": null,
    "hsmPlatform": null,
    "keySize": null,
    "notBefore": "2023-11-14T22:13:20+00:00",
    "recoverableDays": null,
    "recoveryLevel": null,
    "updated": "2023-11-14T22:13:21+00:00"
  },
  "key": {
    "crv": "P-256",
    "d": null,
    "dp": null,
    "dq": null,
    "e": null,
    "k": null,
    "keyOps": [
      "sign"
    ],
    "kid": "https://kv.vault.azure.net/keys/ec/abc",
    "kty": "EC",
    "n": null,
    "p": null,
    "q": null,
    "qi": null,
    "t": null,
    "x": "+/8=",
    "y": "AQ=="
  },
  "managed": true,
  "releasePolicy": {
    "contentType": "application/json; charset=utf-8",
    "encodedPolicy": "{\"a\":1}",
    "immutable": false
  },
  "tags": null
}`},
	} {
		t.Run(name, func(t *testing.T) {
			var k azkeys.KeyBundle
			if err := json.Unmarshal([]byte(tc.response), &k); err != nil {
				t.Fatal(err)
			}
			got, err := keyJSON(k)
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("got:\n%s\nwant:\n%s", got, tc.want)
			}
		})
	}
}

func TestViewKeyOpensFullScreen(t *testing.T) {
	m := homeModel()
	m.loading = false
	it := item{kind: kindKey, id: "/r/kv", title: "signing", vault: "kv"}
	m.stack = append(m.stack, level{list: m.newList(rows([]item{it}), "kv"), crumb: "kv"})
	m = press(m, 'v')
	if !m.loading || m.openKey != openCacheKey(it) {
		t.Fatalf("v should open the key: loading=%v openKey=%q", m.loading, m.openKey)
	}
	next, _ := m.Update(textMsg{res: it, crumb: it.title, header: "key", content: "{}"})
	if top := next.(model).top(); top.detail == nil {
		t.Fatal("key JSON should open in the pager")
	}
}
