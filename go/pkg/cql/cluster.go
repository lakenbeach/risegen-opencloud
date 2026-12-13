// Package cql provides Cassandra cluster configuration for the bridge.
// It is configuration-only: it never opens a session or touches the network.
package cql

import (
	"time"

	"github.com/gocql/gocql"
)

// NewClusterConfig builds a gocql.ClusterConfig for the given hosts,
// keyspace, port and timeout. It does not open a session and leaves the
// driver defaults untouched apart from the fields it is given.
func NewClusterConfig(hosts []string, keyspace string, port int, timeout time.Duration) *gocql.ClusterConfig {
	cfg := gocql.NewCluster(hosts...)
	cfg.Keyspace = keyspace
	cfg.Port = port
	cfg.Timeout = timeout
	return cfg
}
