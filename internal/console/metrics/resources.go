package metrics

import (
	"context"
	"net/http"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// ResourcesAnswer is the answer of GET /v1/stats/machines/{id}/resources: the machine's resource ring, columnar and
// oldest first (metrics.md, "Resource ring"). A time with no sample is absent from T.
type ResourcesAnswer struct {
	MachineID                  string     `json:"machine_id"`
	StepMs                     int64      `json:"step_ms"`
	KeptMs                     int64      `json:"kept_ms"`
	Since                      *int64     `json:"since"`
	ConsoleStartedAt           int64      `json:"console_started_at"`
	ComputedAt                 int64      `json:"computed_at"`
	MemoryFloorBytes           int64      `json:"memory_floor_bytes"`
	T                          []int64    `json:"t"`
	Cores                      []int      `json:"cores"`
	MemoryTotalBytes           []int64    `json:"memory_total_bytes"`
	Load1                      []float64  `json:"load_1"`
	Load5                      []float64  `json:"load_5"`
	Load15                     []float64  `json:"load_15"`
	Load1Max                   []float64  `json:"load_1_max"`
	MemoryAvailableBytes       []int64    `json:"memory_available_bytes"`
	MemoryAvailableMinBytes    []int64    `json:"memory_available_min_bytes"`
	MemoryPressure             []string   `json:"memory_pressure"`
	MemoryPressureSomeAvg10Max []*float64 `json:"memory_pressure_some_avg10_max"`
	SessionsRunningMax         []int      `json:"sessions_running_max"`
	CPUUsedPct                 []*float64 `json:"cpu_used_pct"`
	CPUUsedPctMax              []*float64 `json:"cpu_used_pct_max"`
	SwapTotalBytes             []*int64   `json:"swap_total_bytes"`
	SwapUsedBytes              []*int64   `json:"swap_used_bytes"`
	CPUPressureSomeAvg60Max    []*float64 `json:"cpu_pressure_some_avg60_max"`
	MemoryPressureSomeAvg60Max []*float64 `json:"memory_pressure_some_avg60_max"`
	IOPressureSomeAvg60Max     []*float64 `json:"io_pressure_some_avg60_max"`
}

// getMachineResources answers GET /v1/stats/machines/{id}/resources?step=5m|1m from memory. A machine ID whose ring
// holds samples is answered without a query; any other reference is looked up once, to tell an unknown machine
// (404) from one with no sample.
func (m *Module) getMachineResources(st *store.Store) func(http.ResponseWriter, *http.Request) error {
	return func(w http.ResponseWriter, r *http.Request) error {
		ref, stepText := r.PathValue("id"), r.URL.Query().Get("step")
		ctx := context.WithoutCancel(r.Context())
		return m.cache.serve(w, "resources\x00"+ref+"\x00"+stepText, func() (any, error) {
			return m.machineResources(ctx, st, ref, stepText)
		})
	}
}

func (m *Module) machineResources(ctx context.Context, st *store.Store, ref, stepText string) (*ResourcesAnswer, error) {
	var step int64
	switch stepText {
	case "", "5m":
		step = store.Step5Min
	case "1m":
		step = store.StepMinute
	default:
		return nil, protocol.Invalid("step is 5m or 1m")
	}
	settings, err := st.GetSettings(ctx)
	if err != nil {
		return nil, err
	}
	samples := st.ResourceSamples(ref, step)
	id := ref
	if len(samples) == 0 {
		machines, err := st.ListMachines(ctx, true)
		if err != nil {
			return nil, err
		}
		mc, err := findMachine(machines, ref)
		if err != nil {
			return nil, err
		}
		id = mc.ID
		samples = st.ResourceSamples(id, step)
	}
	out := &ResourcesAnswer{
		MachineID: id, StepMs: step, KeptMs: store.RingKeptMs, ConsoleStartedAt: m.started,
		ComputedAt: m.now().UnixMilli(), MemoryFloorBytes: settings.MemoryFloorBytes,
		T: []int64{}, Cores: []int{}, MemoryTotalBytes: []int64{}, Load1: []float64{}, Load5: []float64{}, Load15: []float64{},
		Load1Max: []float64{}, MemoryAvailableBytes: []int64{}, MemoryAvailableMinBytes: []int64{}, MemoryPressure: []string{},
		MemoryPressureSomeAvg10Max: []*float64{}, SessionsRunningMax: []int{},
		CPUUsedPct: []*float64{}, CPUUsedPctMax: []*float64{}, SwapTotalBytes: []*int64{}, SwapUsedBytes: []*int64{},
		CPUPressureSomeAvg60Max: []*float64{}, MemoryPressureSomeAvg60Max: []*float64{}, IOPressureSomeAvg60Max: []*float64{},
	}
	if len(samples) > 0 {
		out.Since = new(samples[0].T)
	}
	for _, s := range samples {
		out.T = append(out.T, s.T)
		out.Cores = append(out.Cores, s.Cores)
		out.MemoryTotalBytes = append(out.MemoryTotalBytes, s.MemoryTotalBytes)
		out.Load1 = append(out.Load1, s.Load1)
		out.Load5 = append(out.Load5, s.Load5)
		out.Load15 = append(out.Load15, s.Load15)
		out.Load1Max = append(out.Load1Max, s.Load1Max)
		out.MemoryAvailableBytes = append(out.MemoryAvailableBytes, s.MemoryAvailableBytes)
		out.MemoryAvailableMinBytes = append(out.MemoryAvailableMinBytes, s.MemoryAvailableMinBytes)
		out.MemoryPressure = append(out.MemoryPressure, s.MemoryPressure)
		out.MemoryPressureSomeAvg10Max = append(out.MemoryPressureSomeAvg10Max, s.MemoryPressureSomeAvg10Max)
		out.SessionsRunningMax = append(out.SessionsRunningMax, s.SessionsRunningMax)
		out.CPUUsedPct = append(out.CPUUsedPct, s.CPUUsedPct)
		out.CPUUsedPctMax = append(out.CPUUsedPctMax, s.CPUUsedPctMax)
		out.SwapTotalBytes = append(out.SwapTotalBytes, s.SwapTotalBytes)
		out.SwapUsedBytes = append(out.SwapUsedBytes, s.SwapUsedBytes)
		out.CPUPressureSomeAvg60Max = append(out.CPUPressureSomeAvg60Max, s.CPUPressureSomeAvg60Max)
		out.MemoryPressureSomeAvg60Max = append(out.MemoryPressureSomeAvg60Max, s.MemoryPressureSomeAvg60Max)
		out.IOPressureSomeAvg60Max = append(out.IOPressureSomeAvg60Max, s.IOPressureSomeAvg60Max)
	}
	return out, nil
}
