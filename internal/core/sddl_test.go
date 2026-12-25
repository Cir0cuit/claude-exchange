package core

import "testing"

func TestSDDLOnlyMine(t *testing.T) {
	const me, other = "S-1-5-21-1-2-3-1001", "S-1-5-21-1-2-3-1002"
	const mine = "(A;OICIID;FA;;;SY)(A;OICIID;FA;;;BA)(A;OICIID;FA;;;" + me + ")"
	for _, tt := range []struct {
		name, sddl  string
		file, above bool
	}{
		{"a folder of the profile", "O:" + me + "G:BAD:PAI" + mine, true, true},
		{"of the administrators", "O:BAD:AI" + mine, true, true},
		{"of the installer of Windows", "O:S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464D:PAI" + mine, true, true},
		{"others may read", "O:" + me + "D:AI" + mine + "(A;ID;0x1200a9;;;BU)(A;;FRFX;;;WD)(A;;CCSWRPLORC;;;AU)", true, true},
		{"others may change it", "O:" + me + "D:AI" + mine + "(A;OICIID;0x1301bf;;;AU)", false, false},
		{"others may add to it", "O:" + me + "D:AI" + mine + "(A;CI;LC;;;AU)", false, true},
		{"others may write", "O:" + me + "D:AI" + mine + "(A;;FW;;;" + other + ")", false, true},
		{"others may take it over", "O:" + me + "D:AI" + mine + "(A;;WO;;;" + other + ")", false, false},
		{"others may delete in it", "O:" + me + "D:AI" + mine + "(A;;DT;;;" + other + ")", false, false},
		{"only for new files", "O:" + me + "D:AI" + mine + "(A;OICIIO;SDGXGWGR;;;AU)", true, true},
		{"others are refused", "O:" + me + "D:AI(D;;FA;;;" + other + ")" + mine, true, true},
		{"an unknown right", "O:" + me + "D:AI" + mine + "(A;;ZZ;;;" + other + ")", false, false},
		{"of another user", "O:" + other + "D:AI" + mine, false, false},
		{"no list", "O:" + me, false, false},
		{"an open list", "O:" + me + "D:NO_ACCESS_CONTROL", false, false},
		{"nonsense", "O:" + me + "D:(A;;)", false, false},
	} {
		if err := sddlOnlyMine(tt.sddl, me, false); (err == nil) != tt.file {
			t.Errorf("%s: %v", tt.name, err)
		}
		if err := sddlOnlyMine(tt.sddl, me, true); (err == nil) != tt.above {
			t.Errorf("%s, above the file: %v", tt.name, err)
		}
	}
}
