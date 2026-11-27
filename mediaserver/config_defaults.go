package main

import "encoding/json"

// Only a new data directory receives the restrictive default. Legacy files
// with no field preserve the previous external-access setting (false).
func decodeConfig(data []byte, fresh bool) (Config, error) {
	if fresh {
		return Config{LANOnly: true}, nil
	}
	var cfg Config
	err := json.Unmarshal(data, &cfg)
	return cfg, err
}
