package limits

import (
	"fmt"
	"os"
	"strconv"
)

const DefaultArchive = 64 << 20

type Limit struct {
	Env              string
	Default, Maximum int64
}

func (l Limit) Value() int64 {
	if value, err := strconv.ParseInt(os.Getenv(l.Env), 10, 64); err == nil && value > 0 && value <= l.Maximum {
		return value
	}
	return l.Default
}

func (l Limit) Error(subject string, measured uint64) error {
	return fmt.Errorf("%s: measured %d exceeds limit %d (%s)", subject, measured, l.Value(), l.Env)
}

var (
	Archive                = Limit{"MCP_3MF_ARCHIVE_BYTES", DefaultArchive, 256 << 20}
	Entry                  = Limit{"MCP_3MF_ENTRY_BYTES", 128 << 20, 512 << 20}
	Expanded               = Limit{"MCP_3MF_EXPANDED_BYTES", 256 << 20, 1024 << 20}
	Model                  = Limit{"MCP_3MF_MODEL_BYTES", 96 << 20, 256 << 20}
	ModelTotal             = Limit{"MCP_3MF_MODELS_TOTAL_BYTES", 256 << 20, 768 << 20}
	Vertices               = Limit{"MCP_3MF_EXPANDED_VERTICES", 4_000_000, 12_000_000}
	Triangles              = Limit{"MCP_3MF_EXPANDED_TRIANGLES", 8_000_000, 24_000_000}
	GeometryFaces          = Limit{"MCP_GEOMETRY_MAX_FACES", 300_000, 2_000_000}
	GeometryVertices       = Limit{"MCP_GEOMETRY_MAX_VERTICES", 200_000, 1_000_000}
	GeometryBodies         = Limit{"MCP_GEOMETRY_MAX_BODIES", 32, 128}
	GeometryOperations     = Limit{"MCP_GEOMETRY_MAX_OPERATIONS", 32, 64}
	GeometrySources        = Limit{"MCP_GEOMETRY_MAX_SOURCES", 4, 8}
	GeometryBytes          = Limit{"MCP_GEOMETRY_MAX_BYTES", 64 << 20, 512 << 20}
	GeometryTempBytes      = Limit{"MCP_GEOMETRY_MAX_TEMP_BYTES", 128 << 20, 512 << 20}
	GeometryRuntimeSeconds = Limit{"MCP_GEOMETRY_MAX_RUNTIME_SECONDS", 60, 300}
	GeometryParallelism    = Limit{"MCP_GEOMETRY_MAX_PARALLELISM", 1, 4}
	GeometryWorkerMemoryMB = Limit{"MCP_GEOMETRY_WORKER_MEMORY_MB", 512, 2048}
)

func Validate() error {
	for _, l := range []Limit{
		Archive, Entry, Expanded, Model, ModelTotal, Vertices, Triangles,
		GeometryFaces, GeometryVertices, GeometryBodies, GeometryOperations,
		GeometrySources, GeometryBytes, GeometryTempBytes, GeometryRuntimeSeconds,
		GeometryParallelism, GeometryWorkerMemoryMB,
	} {
		if raw, set := os.LookupEnv(l.Env); set {
			v, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || v < 1 || v > l.Maximum {
				return fmt.Errorf("%s must be an integer in [1,%d]", l.Env, l.Maximum)
			}
		}
	}
	return nil
}
