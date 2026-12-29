package corebridge

// FileDialogRequestDTO describes a captured headless file dialog request.
type FileDialogRequestDTO struct {
	Kind            string // "open" | "save"
	Title           string
	Multiple        bool
	Directories     bool
	Name            string
	Directory       string
	AllowedSuffixes []string
	ParentWindowID  uint64
}

// PendingFileDialogHandle represents a held headless file dialog request.
type PendingFileDialogHandle interface {
	Request() FileDialogRequestDTO
	Canceled() bool
	ResolveOpen(files []any, err error) bool
	ResolveSave(file any, err error) bool
	CompleteNativeClose()
}

// FileDialogBridge exposes headless file dialog stubbing and inspection hooks.
type FileDialogBridge interface {
	StubOpenFiles(files []any, err error)
	StubSaveFile(file any, err error)
	HoldFileDialogs(hold bool)
	PendingFileDialogs() []PendingFileDialogHandle
	FileDialogRequests() []FileDialogRequestDTO
	ClearFileDialogRequests()
}
