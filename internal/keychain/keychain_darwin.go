//go:build darwin && cgo

package keychain

/*
#cgo LDFLAGS: -framework CoreFoundation -framework Security
#include <CoreFoundation/CoreFoundation.h>
#include <Security/Security.h>
#include <stdlib.h>

enum { relayAdd, relayRead, relayRemove };

static OSStatus relayKeychain(int operation, const char *account, const void *password,
                              CFIndex length, CFTypeRef *result) {
    CFStringRef accountString = CFStringCreateWithCString(kCFAllocatorDefault, account, kCFStringEncodingUTF8);
    if (!accountString) return errSecParam;
    CFMutableDictionaryRef query = CFDictionaryCreateMutable(kCFAllocatorDefault, 0,
        &kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
    if (!query) {
        CFRelease(accountString);
        return errSecAllocate;
    }
    CFDictionarySetValue(query, kSecClass, kSecClassGenericPassword);
    CFDictionarySetValue(query, kSecAttrService, CFSTR("com.dwickycandralesmana.relay.database"));
    CFDictionarySetValue(query, kSecAttrAccount, accountString);
    CFRelease(accountString);

    OSStatus status;
    if (operation == relayAdd) {
        CFDataRef data = CFDataCreate(kCFAllocatorDefault, password, length);
        if (!data) {
            CFRelease(query);
            return errSecAllocate;
        }
        CFDictionarySetValue(query, kSecValueData, data);
        CFRelease(data);
        status = SecItemAdd(query, NULL);
    } else if (operation == relayRead) {
        CFDictionarySetValue(query, kSecReturnData, kCFBooleanTrue);
        CFDictionarySetValue(query, kSecMatchLimit, kSecMatchLimitOne);
        status = SecItemCopyMatching(query, result);
    } else {
        status = SecItemDelete(query);
    }
    CFRelease(query);
    return status;
}
*/
import "C"

import (
	"fmt"
	"unsafe"
)

func Available() bool { return true }

func Add(account, password string) error {
	name := C.CString(account)
	defer C.free(unsafe.Pointer(name))
	status := C.relayKeychain(C.relayAdd, name, unsafe.Pointer(unsafe.StringData(password)), C.CFIndex(len(password)), nil)
	return statusError(status)
}

func Read(account string) (string, error) {
	name := C.CString(account)
	defer C.free(unsafe.Pointer(name))
	var result C.CFTypeRef
	if err := statusError(C.relayKeychain(C.relayRead, name, nil, 0, &result)); err != nil {
		return "", err
	}
	defer C.CFRelease(result)
	data := C.CFDataRef(result)
	return string(C.GoBytes(unsafe.Pointer(C.CFDataGetBytePtr(data)), C.int(C.CFDataGetLength(data)))), nil
}

func Remove(account string) error {
	name := C.CString(account)
	defer C.free(unsafe.Pointer(name))
	status := C.relayKeychain(C.relayRemove, name, nil, 0, nil)
	if status == C.errSecItemNotFound {
		return nil
	}
	return statusError(status)
}

func statusError(status C.OSStatus) error {
	switch status {
	case C.errSecSuccess:
		return nil
	case C.errSecItemNotFound:
		return fmt.Errorf("The database password is missing from macOS Keychain. Re-enter it in the connection settings.")
	case C.errSecAuthFailed, C.errSecInteractionNotAllowed, C.errSecUserCanceled:
		return fmt.Errorf("macOS Keychain denied access. Unlock your keychain and allow Relay to access the password.")
	default:
		return fmt.Errorf("macOS Keychain returned error %d.", status)
	}
}
