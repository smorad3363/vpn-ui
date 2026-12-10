package service

import "testing"

func TestPanelReleasePinAndChecksum(t *testing.T) {
	tag,err:=panelReleaseTag("RELEASE_TAG=\"${VPNUI_RELEASE:-v1.10.0-rc.8-ui.11-hotfix.1}\"\n")
	if err!=nil || tag!="v1.10.0-rc.8-ui.11-hotfix.1" { t.Fatalf("pin: %q %v",tag,err) }
	if panelReleaseVersion(tag)!="1.10.0-rc.8-ui.11" { t.Fatal("display version changed") }
	if _,err:=panelReleaseTag("RELEASE_TAG=latest");err==nil { t.Fatal("invalid pin accepted") }
	hash:="0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	got,err:=panelChecksum(hash+"  stargate-ui-amd64\n")
	if err!=nil || got!=hash { t.Fatal("checksum missing") }
	if _,err:=panelChecksum(hash+"  other");err==nil { t.Fatal("wrong asset accepted") }
	if !panelReleaseIsOlder("1.10.0-rc.8-ui.10","1.10.0-rc.8-ui.11") { t.Fatal("downgrade not recognized") }
}
