package protocol

// Machine is optional metadata. It contains no host name, IP, serial or credentials.
type Machine struct {
	OS        string `json:"os"`
	Kernel    string `json:"kernel,omitempty"`
	CPUs      int    `json:"cpus"`
	MemoryMiB int64  `json:"memoryMiB,omitempty"`
	Mode      string `json:"mode"`
}
