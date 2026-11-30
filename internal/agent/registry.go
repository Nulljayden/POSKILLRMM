package agent

import (
	"context"
	"encoding/json"
	"sort"

	"github.com/nulljayden/poskillrmm/internal/proto"
)

type rpcFunc func(ctx context.Context, a *Agent, params json.RawMessage) (any, error)
type streamFunc func(ctx context.Context, a *Agent, params json.RawMessage, fc proto.FrameConn) error

type feature struct {
	name    string
	rpcs    map[string]rpcFunc
	streams map[string]streamFunc
}

var (
	features    = map[string]*feature{}
	rpcIndex    = map[string]string{} // method -> feature
	streamIndex = map[string]string{} // stream kind -> feature
)

// register is called from init() in each feature file. Feature files are
// excluded at build time with tags like `no_terminal`, which is how the server
// builds agents customised to a feature set.
func register(name string, rpcs map[string]rpcFunc, streams map[string]streamFunc) {
	f := features[name]
	if f == nil {
		f = &feature{name: name, rpcs: map[string]rpcFunc{}, streams: map[string]streamFunc{}}
		features[name] = f
	}
	for k, v := range rpcs {
		f.rpcs[k] = v
		rpcIndex[k] = name
	}
	for k, v := range streams {
		f.streams[k] = v
		streamIndex[k] = name
	}
}

// CompiledFeatures lists features built into this binary.
func CompiledFeatures() []string {
	out := []string{"metrics"}
	for k := range features {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

var _ = proto.Version
