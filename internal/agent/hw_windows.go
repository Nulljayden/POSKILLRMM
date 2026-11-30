package agent

import (
	"context"
	"encoding/json"
	"time"
)

type hwInfo struct{ manufacturer, model, serial, bios, uuid string }

func hardwareInfo() hwInfo {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	out, err := runPS(ctx, `$cs=Get-CimInstance Win32_ComputerSystem; $b=Get-CimInstance Win32_BIOS; $p=Get-CimInstance Win32_ComputerSystemProduct; [pscustomobject]@{m=$cs.Manufacturer;mo=$cs.Model;s=$b.SerialNumber;b=($b.Manufacturer+' '+$b.SMBIOSBIOSVersion);u=$p.UUID} | ConvertTo-Json -Compress`)
	if err != nil {
		return hwInfo{}
	}
	var r struct{ M, Mo, S, B, U string }
	json.Unmarshal([]byte(out), &r)
	return hwInfo{r.M, r.Mo, r.S, r.B, r.U}
}

func containerID() string { return "" }
func hasLocalIPMI() bool  { return false }
