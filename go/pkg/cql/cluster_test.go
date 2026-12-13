package cql

import (
	"testing"
	"time"
)

// TestNewClusterConfigControl is the mandatory passing control: it proves the
// function returns a real, non-nil config carrying the exact inputs.
func TestNewClusterConfigControl(t *testing.T) {
	cfg := NewClusterConfig([]string{"127.0.0.1"}, "engagerise", 19042, 2*time.Second)
	if cfg == nil {
		t.Fatal("control: NewClusterConfig returned nil")
	}
	if cfg.Keyspace != "engagerise" {
		t.Errorf("control: Keyspace = %q, want %q", cfg.Keyspace, "engagerise")
	}
	if cfg.Port != 19042 {
		t.Errorf("control: Port = %d, want 19042", cfg.Port)
	}
	if cfg.Timeout != 2*time.Second {
		t.Errorf("control: Timeout = %v, want 2s", cfg.Timeout)
	}
	if len(cfg.Hosts) != 1 || cfg.Hosts[0] != "127.0.0.1" {
		t.Errorf("control: Hosts = %v, want [127.0.0.1]", cfg.Hosts)
	}
}

// TestNewClusterConfigHostCount is the host counter: the returned config must
// carry exactly as many hosts as the input, for 1, 2 and 3 hosts. An
// implementation that pins one host, drops the last, or ignores the parameter
// fails here.
func TestNewClusterConfigHostCount(t *testing.T) {
	cases := []struct {
		name  string
		hosts []string
		want  int
	}{
		{"one host", []string{"10.0.0.1"}, 1},
		{"two hosts", []string{"10.0.0.1", "10.0.0.2"}, 2},
		{"three hosts", []string{"10.0.0.1", "10.0.0.2", "10.0.0.3"}, 3},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := NewClusterConfig(tc.hosts, "ks", 9042, time.Second)
			if cfg == nil {
				t.Fatalf("host counter: NewClusterConfig returned nil for %d hosts", tc.want)
			}
			if len(cfg.Hosts) != tc.want {
				t.Errorf("host counter: len(Hosts) = %d, want %d (Hosts=%v)", len(cfg.Hosts), tc.want, cfg.Hosts)
			}
			for i, h := range tc.hosts {
				if i >= len(cfg.Hosts) || cfg.Hosts[i] != h {
					t.Errorf("host counter: Hosts[%d] = %v, want %q", i, cfg.Hosts, h)
				}
			}
		})
	}
}

// TestNewClusterConfigFieldPropagation checks that Keyspace, Port and Timeout
// propagate for every case of the table, not only the control.
func TestNewClusterConfigFieldPropagation(t *testing.T) {
	cases := []struct {
		name     string
		hosts    []string
		keyspace string
		port     int
		timeout  time.Duration
	}{
		{"one host", []string{"10.0.0.1"}, "engagerise", 19042, 2*time.Second},
		{"two hosts", []string{"10.0.0.1", "10.0.0.2"}, "other_ks", 9042, 500 * time.Millisecond},
		{"three hosts", []string{"10.0.0.1", "10.0.0.2", "10.0.0.3"}, "third", 7000, 30 * time.Second},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := NewClusterConfig(tc.hosts, tc.keyspace, tc.port, tc.timeout)
			if cfg == nil {
				t.Fatal("field propagation: NewClusterConfig returned nil")
			}
			if cfg.Keyspace != tc.keyspace {
				t.Errorf("field propagation: Keyspace = %q, want %q", cfg.Keyspace, tc.keyspace)
			}
			if cfg.Port != tc.port {
				t.Errorf("field propagation: Port = %d, want %d", cfg.Port, tc.port)
			}
			if cfg.Timeout != tc.timeout {
				t.Errorf("field propagation: Timeout = %v, want %v", cfg.Timeout, tc.timeout)
			}
		})
	}
}
