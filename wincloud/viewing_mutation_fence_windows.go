//go:build windows && amd64

package wincloud

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"syscall"
	"unsafe"
)

// Windows SDK CF_OPERATION_PARAMETERS is an aligned C union:
// ParamSize ULONG (4), alignment padding (4), AckDelete/AckRename
// Flags ULONG (4) + CompletionStatus NTSTATUS (4). ParamSize MUST
// be 16 on amd64 (not 12), even though the two named fields are 4+4.
// Any other size can leave an Explorer delete/rename waiting indefinitely.
const (
	cbNotifyDelete      uint32 = 9
	cbNotifyFileClose   uint32 = 6
	cbNotifyRename      uint32 = 11
	opAckDelete         uint32 = 6
	opAckRename         uint32 = 7
	statusCloudReadOnly int32  = -1073688820 // STATUS_CLOUD_FILE_READ_ONLY_VOLUME = 0xC000CF0C
)

// CF_PROCESS_INFO is valid only when CfConnectSyncRoot requests process
// information. Unknown process identity is never trusted for a rename.
type mutationProcessInfo struct {
	StructSize    uint32
	ProcessID     uint32
	ImagePath     uintptr
	PackageName   uintptr
	ApplicationID uintptr
	CommandLine   uintptr
	SessionID     uint32
}

type mutationAck struct {
	ParamSize uint32
	_         uint32 // mandatory x64 alignment padding before union
	Flags     uint32
	Status    int32
}

var notifyDeleteCallback = syscall.NewCallback(dispatchViewingDelete)
var notifyRenameCallback = syscall.NewCallback(dispatchViewingRename)
var notifyFileCloseCallback = syscall.NewCallback(dispatchViewingFileClose)

func guardedTreeCallbacks(guard bool) [5]callbackRegistration {
	result := [5]callbackRegistration{{Type: 0, Callback: treeCallback}, {Type: 0xffffffff}}
	if guard {
		result[1] = callbackRegistration{Type: cbNotifyDelete, Callback: notifyDeleteCallback}
		result[2] = callbackRegistration{Type: cbNotifyRename, Callback: notifyRenameCallback}
		result[3] = callbackRegistration{Type: cbNotifyFileClose, Callback: notifyFileCloseCallback}
		result[4] = callbackRegistration{Type: 0xffffffff}
	}
	return result
}

func dispatchViewingFileClose(info *callbackInfo, _ *fetchParams) uintptr {
	if info == nil || info.Size < uint32(unsafe.Sizeof(callbackInfo{})) {
		return 0
	}
	entry, ok := treeProviders.Load(info.Context)
	if !ok {
		return 0
	}
	provider := entry.(*treeProvider)
	provider.fileCloses.Add(1)
	if provider.legacyDelete {
		if e := provider.legacyFence.closed(info); e != nil {
			provider.fail(e)
		}
	}
	provider.mu.Lock()
	onClose := provider.onFileClose
	provider.mu.Unlock()
	if onClose != nil {
		onClose(info)
	}
	// Completion notification is observational: never call CfExecute.
	return 0
}

// Keep callbacks local. Never read file content, run an HTTP
// request or take a mutex used by the caller that triggered this callback.
// Only exact, already-registered personal viewing roots may activate this
// guard. Generated writable test roots intentionally never enable it.
func denyViewingMutation(info *callbackInfo, parameters *fetchParams, operation uint32) uintptr {
	if info == nil || info.Size < uint32(unsafe.Sizeof(callbackInfo{})) {
		return 0
	}
	entry, ok := treeProviders.Load(info.Context)
	if !ok {
		return 0
	}
	provider := entry.(*treeProvider)
	if !provider.denyChanges.Load() {
		return 0
	}
	provider.deniedChanges.Add(1)
	op := operationInfo{
		Size: uint32(unsafe.Sizeof(operationInfo{})), Type: operation,
		Connection: info.Connection, Transfer: info.Transfer,
		Correlation: info.Correlation, Request: info.Request,
	}
	status := statusCloudReadOnly
	if operation == opAckRename && provider.allowVerifiedRename.Load() && info.Process != nil {
		origin := (*mutationProcessInfo)(info.Process)
		if origin.StructSize >= 8 && origin.ProcessID == uint32(os.Getpid()) {
			status = 0 // verified provider-owned remote rename only
		}
	}
	if operation == opAckRename && status != 0 {
		provider.mu.Lock()
		rename := provider.allowUserRename
		provider.mu.Unlock()
		if rename != nil && rename(info, parameters) == nil {
			status = 0
		}
	}
	if operation == opAckDelete {
		provider.mu.Lock()
		stage := provider.stageScopedDelete
		provider.mu.Unlock()
		if stage != nil && stage(info) == nil {
			status = 0 // C: journal fsynced before Explorer delete proceeds
		}
	}
	if operation == opAckDelete && status != 0 && provider.legacyDelete {
		if e := provider.holdDelete(info); e != nil {
			provider.fail(e)
		}
	}
	params := mutationAck{ParamSize: uint32(unsafe.Sizeof(mutationAck{})), Status: status}
	if params.ParamSize != 16 || op.Size != 48 {
		provider.fail(errors.New("Cloud Files mutation acknowledgement ABI mismatch"))
		return 0
	}
	value, _, _ := execute.Call(uintptr(unsafe.Pointer(&op)), uintptr(unsafe.Pointer(&params)))
	runtime.KeepAlive(info)
	if err := hresult("CfExecute read-only mutation refusal", value); err != nil {
		provider.fail(fmt.Errorf("failed to refuse viewing-only modification: %w", err))
	}
	return 0
}
func dispatchViewingDelete(info *callbackInfo, _ *fetchParams) uintptr {
	return denyViewingMutation(info, nil, opAckDelete)
}
func dispatchViewingRename(info *callbackInfo, parameters *fetchParams) uintptr {
	return denyViewingMutation(info, parameters, opAckRename)
}
