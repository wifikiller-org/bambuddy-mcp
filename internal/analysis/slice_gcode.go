package analysis

import (
	"bytes"
	"slices"
	"strconv"
	"strings"
)

// Record explicit setpoints from the file. Conditions, macros, tool state
// and the physical temperature are independent of this evidence.
func gcodeTemperatures(data []byte) map[string][]float64 {
	out := map[string][]float64{}
	for line := range bytes.SplitSeq(data, []byte{'\n'}) {
		line = bytes.TrimLeft(line, " \t")
		if len(line) < 5 || line[0] != 'M' {
			continue
		}
		switch string(line[:4]) {
		case "M104", "M109", "M140", "M190":
		default:
			continue
		}
		code, _, _ := bytes.Cut(line, []byte(";"))
		fields := strings.Fields(string(code))
		if len(fields) < 2 || len(fields[0]) != 4 {
			continue
		}
		for _, field := range fields[1:] {
			if strings.HasPrefix(field, "S") || strings.HasPrefix(field, "R") {
				temp, err := strconv.ParseFloat(field[1:], 64)
				key := fields[0] + " " + field[:1]
				if err == nil && nonnegative(temp) && len(out[key]) < 64 && !slices.Contains(out[key], temp) {
					out[key] = append(out[key], temp)
				}
			}
		}
	}
	return out
}
