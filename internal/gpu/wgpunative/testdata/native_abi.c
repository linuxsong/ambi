#include <stddef.h>
#include <stdint.h>

// The by-value shapes from webgpu.h, kept self-contained so the ABI test
// can run with just a C compiler. The Go layout generator checks the header layouts.
typedef struct {
    const char *data;
    size_t length;
} StringView;

typedef struct {
    uint64_t id;
} Future;

typedef struct {
    const void *next_in_chain;
    uint32_t mode;
    void (*callback)(uint32_t, StringView, void *, void *);
    void *userdata1;
    void *userdata2;
} BufferMapCallbackInfo;

typedef struct {
    const void *next_in_chain;
    StringView vendor;
    StringView architecture;
    StringView device;
    StringView description;
    uint32_t backend_type;
    uint32_t adapter_type;
    uint32_t vendor_id;
    uint32_t device_id;
    uint32_t subgroup_min_size;
    uint32_t subgroup_max_size;
} AdapterInfo;

typedef struct {
    const void *next_in_chain;
    uint64_t usages;
    size_t format_count;
    const uint32_t *formats;
    size_t present_mode_count;
    const uint32_t *present_modes;
    size_t alpha_mode_count;
    const uint32_t *alpha_modes;
} SurfaceCapabilities;

static uint32_t markers[4];

uint32_t *ambi_abi_markers(void) {
    return markers;
}

uint32_t ambi_abi_check_string_view(StringView view) {
    return view.data == (const char *) markers && view.length == UINT64_C(0x123456789abcdef0);
}

Future ambi_abi_buffer_map_async(void *buffer, uint64_t mode, size_t offset, size_t size, BufferMapCallbackInfo info) {
    if (buffer != &markers[0] || mode != 1 || offset != 23 || size != 41 ||
        info.next_in_chain != &markers[1] || info.mode != 2 || info.callback == NULL ||
        info.userdata1 == NULL || info.userdata2 != &markers[2]) {
        return (Future) {0};
    }

    static const char message[] = "message from C";
    info.callback(7, (StringView) {message, sizeof(message) - 1}, info.userdata1, info.userdata2);
    return (Future) {UINT64_C(0xfedcba9876543210)};
}

void ambi_abi_copy_adapter_info(AdapterInfo value, AdapterInfo *out) {
    *out = value;
}

void ambi_abi_copy_surface_caps(SurfaceCapabilities value, SurfaceCapabilities *out) {
    *out = value;
}

typedef void (*LogCallback)(uint32_t level, StringView message, void *userdata);

uint32_t ambi_abi_invoke_log_callback(LogCallback cb, void *userdata) {
    if (cb == NULL || userdata != &markers[2]) {
        return 0;
    }
    static const char message[] = "log from C";
    cb(2, (StringView) {message, sizeof(message) - 1}, userdata);
    return 1;
}
