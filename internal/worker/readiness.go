package worker

import (
	"errors"
	"io"
	"net"
	"os"
	"time"
)

// Docker mounts a private tmpfs here. A live socket avoids both stale ready
// files across restarts and unauthenticated requests to the mTLS listener.
const readySocket = "/tmp/mesh-worker-ready.sock"

func serveReadiness(path string) (func(), error) {
	listener, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			_ = conn.SetWriteDeadline(time.Now().Add(time.Second))
			_, _ = conn.Write([]byte{1})
			_ = conn.Close()
		}
	}()
	return func() { _ = listener.Close() }, nil
}

// CheckReady only reports a locally initialized Worker. Pairing is separate.
func CheckReady() error {
	if os.Getenv("MESH_CONTAINER") != "1" {
		return errors.New("container readiness probe is disabled")
	}
	return probeReadiness(readySocket)
}

func probeReadiness(path string) error {
	conn, err := net.DialTimeout("unix", path, time.Second)
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := conn.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		return err
	}
	var reply [1]byte
	if _, err := io.ReadFull(conn, reply[:]); err != nil {
		return err
	}
	if reply[0] != 1 {
		return errors.New("worker not ready")
	}
	return nil
}
