package agent

import (
	"encoding/json"

	"github.com/nulljayden/poskillrmm/internal/proto"
)

// runPTYStream is shared by the terminal and IPMI Serial-over-LAN.
func runPTYStream(fc proto.FrameConn, argv []string, env []string, cols, rows int) error {
	if cols <= 0 {
		cols = 120
	}
	if rows <= 0 {
		rows = 32
	}
	pt, err := startPTY(argv, env, cols, rows)
	if err != nil {
		return err
	}
	defer pt.Close()
	go func() {
		for {
			t, d, err := fc.ReadFrame()
			if err != nil {
				pt.Close()
				return
			}
			if t == proto.FrameText {
				var c struct {
					Resize []int `json:"resize"`
				}
				if json.Unmarshal(d, &c) == nil && len(c.Resize) == 2 {
					pt.Resize(c.Resize[0], c.Resize[1])
				}
				continue
			}
			if _, err := pt.Write(d); err != nil {
				return
			}
		}
	}()
	buf := make([]byte, 32<<10)
	for {
		n, err := pt.Read(buf)
		if n > 0 {
			if werr := fc.WriteFrame(proto.FrameBinary, append([]byte(nil), buf[:n]...)); werr != nil {
				break
			}
		}
		if err != nil {
			break
		}
	}
	code := pt.Wait()
	fc.WriteFrame(proto.FrameText, proto.MustJSON(map[string]int{"exit": code}))
	return nil
}
