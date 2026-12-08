package main

/*
#cgo LDFLAGS: -framework Security -framework CoreFoundation
#include <stdlib.h>
#include <string.h>
#include <CoreFoundation/CoreFoundation.h>
#include <Security/Security.h>

static CFMutableDictionaryRef tokenQuery(const char *service, const char *account) {
	CFStringRef s = CFStringCreateWithCString(NULL, service, kCFStringEncodingUTF8);
	CFStringRef a = CFStringCreateWithCString(NULL, account, kCFStringEncodingUTF8);
	CFMutableDictionaryRef q = CFDictionaryCreateMutable(NULL, 0,
		&kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
	CFDictionarySetValue(q, kSecClass, kSecClassGenericPassword);
	CFDictionarySetValue(q, kSecAttrService, s);
	CFDictionarySetValue(q, kSecAttrAccount, a);
	CFRelease(s);
	CFRelease(a);
	return q;
}

static int tokenDelete(const char *service, const char *account) {
	CFMutableDictionaryRef q = tokenQuery(service, account);
	OSStatus st = SecItemDelete(q);
	CFRelease(q);
	return (int)st;
}

// tokenSet changes the item that is there, and adds one only when there is
// none: an item deleted first would be lost if the add after it failed.
static int tokenSet(const char *service, const char *account, const void *data, int length) {
	CFMutableDictionaryRef q = tokenQuery(service, account);
	CFDataRef d = CFDataCreate(NULL, data, length);
	CFMutableDictionaryRef change = CFDictionaryCreateMutable(NULL, 0,
		&kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
	CFDictionarySetValue(change, kSecValueData, d);
	OSStatus st = SecItemUpdate(q, change);
	if (st == errSecItemNotFound) {
		CFDictionarySetValue(q, kSecValueData, d);
		st = SecItemAdd(q, NULL);
	}
	CFRelease(change);
	CFRelease(d);
	CFRelease(q);
	return (int)st;
}

// tokenGet gives the stored bytes in *out, which the caller frees.
static int tokenGet(const char *service, const char *account, void **out, int *length) {
	CFMutableDictionaryRef q = tokenQuery(service, account);
	CFDictionarySetValue(q, kSecReturnData, kCFBooleanTrue);
	CFDictionarySetValue(q, kSecMatchLimit, kSecMatchLimitOne);
	CFTypeRef found = NULL;
	OSStatus st = SecItemCopyMatching(q, &found);
	CFRelease(q);
	if (st != errSecSuccess || found == NULL) {
		return (int)st;
	}
	CFDataRef d = (CFDataRef)found;
	*length = (int)CFDataGetLength(d);
	*out = malloc(*length > 0 ? *length : 1);
	memcpy(*out, CFDataGetBytePtr(d), *length);
	CFRelease(found);
	return (int)errSecSuccess;
}

static int tokenOK(void)       { return (int)errSecSuccess; }
static int tokenNotFound(void) { return (int)errSecItemNotFound; }
*/
import "C"

import (
	"fmt"
	"unsafe"
)

// The Keychain item the token is kept in.
const (
	keychainService = "djtools: Discogs token"
	keychainAccount = "discogs"
)

// newTokenStore is the system's place for the token: the login Keychain. The
// token reaches it through the Security framework, in this process: it is
// never an argument of another command, where other processes could read it.
func newTokenStore() tokenStore { return keychain{} }

type keychain struct{}

// keychainError names a Security framework status. It never holds the token.
func keychainError(what string, status C.int) error {
	return fmt.Errorf("the Keychain could not %s the token (status %d)", what, int(status))
}

func keychainNames() (service, account *C.char, free func()) {
	service, account = C.CString(keychainService), C.CString(keychainAccount)
	return service, account, func() {
		C.free(unsafe.Pointer(service))
		C.free(unsafe.Pointer(account))
	}
}

func (keychain) Get() (string, error) {
	service, account, free := keychainNames()
	defer free()
	var out unsafe.Pointer
	var length C.int
	switch st := C.tokenGet(service, account, &out, &length); st {
	case C.tokenOK():
		defer C.free(out)
		return C.GoStringN((*C.char)(out), length), nil
	case C.tokenNotFound():
		return "", nil
	default:
		return "", keychainError("read", st)
	}
}

func (keychain) Set(token string) error {
	service, account, free := keychainNames()
	defer free()
	data := C.CBytes([]byte(token))
	defer C.free(data)
	if st := C.tokenSet(service, account, data, C.int(len(token))); st != C.tokenOK() {
		return keychainError("save", st)
	}
	return nil
}

func (keychain) Delete() error {
	service, account, free := keychainNames()
	defer free()
	if st := C.tokenDelete(service, account); st != C.tokenOK() && st != C.tokenNotFound() {
		return keychainError("remove", st)
	}
	return nil
}
