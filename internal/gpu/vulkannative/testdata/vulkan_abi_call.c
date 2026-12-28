#include <stddef.h>
#include <stdint.h>
#include <string.h>

typedef struct {
    float x;
    float y;
    float width;
    float height;
    float min_depth;
    float max_depth;
} AbiViewport;

static uint32_t abi_marker_mem[4];
static uint32_t abi_marker_buf[4];
static uint32_t abi_marker_img[4];
static uint8_t abi_marker_cmd[8];
static uint8_t abi_marker_dev[8];

void *abi_test_marker_cmd(void) { return abi_marker_cmd; }
void *abi_test_marker_dev(void) { return abi_marker_dev; }
void *abi_test_marker_mem(void) { return abi_marker_mem; }
void *abi_test_marker_buf(void) { return abi_marker_buf; }
void *abi_test_marker_img(void) { return abi_marker_img; }

static uint32_t last_barrier_ok = 0;

// Exact 10-argument PFN_vkCmdPipelineBarrier prototype to catch amd64
// (6 reg + 4 stack) and arm64 (8 reg + 2 stack) argument placement errors.
void abi_test_cmd_pipeline_barrier(
    void *cmd,
    uint32_t src_stage,
    uint32_t dst_stage,
    uint32_t dep_flags,
    uint32_t mem_count,
    const void *mems,
    uint32_t buf_count,
    const void *bufs,
    uint32_t img_count,
    const void *imgs) {
    last_barrier_ok =
        cmd == abi_marker_cmd &&
        src_stage == UINT32_C(0x11223344) &&
        dst_stage == UINT32_C(0x55667788) &&
        dep_flags == UINT32_C(0x99aabbcc) &&
        mem_count == UINT32_C(0x01020304) &&
        mems == abi_marker_mem &&
        buf_count == UINT32_C(0x05060708) &&
        bufs == abi_marker_buf &&
        img_count == UINT32_C(0x090a0b0c) &&
        imgs == abi_marker_img;
}

uint32_t abi_test_last_barrier_ok(void) {
    return last_barrier_ok;
}

uint32_t abi_test_non_dispatchable_u64(
    void *dev,
    uint64_t handle,
    uint64_t offset,
    uint64_t size,
    uint64_t *out) {
    if (dev != abi_marker_dev || out == NULL) {
        return 0;
    }
    if (handle != UINT64_C(0xfedcba9876543210) ||
        offset != UINT64_C(0x0123456789abcdef) ||
        size != UINT64_C(0xa5a55a5a0f0ff0f0)) {
        return 0;
    }
    *out = handle ^ offset ^ size;
    return 1;
}

uint32_t abi_test_viewport_neg_height(const AbiViewport *vp, uint32_t *out_bits) {
    if (vp == NULL || out_bits == NULL) {
        return 0;
    }
    memcpy(&out_bits[0], &vp->x, sizeof(uint32_t));
    memcpy(&out_bits[1], &vp->y, sizeof(uint32_t));
    memcpy(&out_bits[2], &vp->width, sizeof(uint32_t));
    memcpy(&out_bits[3], &vp->height, sizeof(uint32_t));
    memcpy(&out_bits[4], &vp->min_depth, sizeof(uint32_t));
    memcpy(&out_bits[5], &vp->max_depth, sizeof(uint32_t));
    return 1;
}

static uint32_t last_sem_probe_mask = 0;

// Exact Vulkan 1.2 Timeline Semaphore prototypes for amd64/arm64 ABI checks.
int32_t abi_test_create_semaphore(
    void *dev,
    const void *create_info,
    const void *alloc,
    uint64_t *out_sem) {
    if (dev != abi_marker_dev || create_info != abi_marker_mem || alloc != NULL || out_sem == NULL) {
        return -1;
    }
    *out_sem = UINT64_C(0x1122334455667788);
    last_sem_probe_mask |= (1u << 0);
    return 0;
}

void abi_test_destroy_semaphore(
    void *dev,
    uint64_t sem,
    const void *alloc) {
    if (dev == abi_marker_dev && sem == UINT64_C(0x1122334455667788) && alloc == NULL) {
        last_sem_probe_mask |= (1u << 1);
    }
}

int32_t abi_test_wait_semaphores(
    void *dev,
    const void *wait_info,
    uint64_t timeout) {
    if (dev != abi_marker_dev || wait_info != abi_marker_buf || timeout != UINT64_C(0xfedcba9876543210)) {
        return -1;
    }
    last_sem_probe_mask |= (1u << 2);
    return 2; // VK_TIMEOUT sentinel verifies signed int32 return
}

int32_t abi_test_signal_semaphore(
    void *dev,
    const void *signal_info) {
    if (dev != abi_marker_dev || signal_info != abi_marker_img) {
        return -1;
    }
    last_sem_probe_mask |= (1u << 3);
    return 0;
}

int32_t abi_test_get_semaphore_counter_value(
    void *dev,
    uint64_t sem,
    uint64_t *out_val) {
    if (dev != abi_marker_dev || sem != UINT64_C(0x1122334455667788) || out_val == NULL) {
        return -1;
    }
    *out_val = UINT64_C(0xa5a55a5a0f0ff0f0);
    last_sem_probe_mask |= (1u << 4);
    return 0;
}

uint32_t abi_test_sem_probe_mask(void) {
    return last_sem_probe_mask;
}

static uint32_t last_wsi_probe_mask = 0;

int32_t abi_test_create_xlib_surface_khr(
    void *inst,
    const void *create_info,
    const void *alloc,
    uint64_t *out_surface) {
    if (inst != abi_marker_dev || create_info != abi_marker_mem || alloc != NULL || out_surface == NULL) {
        return -1;
    }
    *out_surface = UINT64_C(0x2233445566778899);
    last_wsi_probe_mask |= (1u << 0);
    return 0;
}

int32_t abi_test_acquire_next_image_khr(
    void *dev,
    uint64_t swapchain,
    uint64_t timeout,
    uint64_t sem,
    uint64_t fence,
    uint32_t *out_image_index) {
    if (dev != abi_marker_dev ||
        swapchain != UINT64_C(0x0123456789abcdef) ||
        timeout != UINT64_C(0xfedcba9876543210) ||
        sem != UINT64_C(0x1111222233334444) ||
        fence != UINT64_C(0x5555666677778888) ||
        out_image_index == NULL) {
        return -1;
    }
    *out_image_index = 2u;
    last_wsi_probe_mask |= (1u << 1);
    return 1000001003; // VK_SUBOPTIMAL_KHR sentinel
}

int32_t abi_test_queue_present_khr(
    void *queue,
    const void *present_info) {
    if (queue != abi_marker_cmd || present_info != abi_marker_buf) {
        return -1;
    }
    last_wsi_probe_mask |= (1u << 2);
    return -1000001004; // VK_ERROR_OUT_OF_DATE_KHR sentinel
}

int32_t abi_test_create_wayland_surface_khr(
    void *inst,
    const void *create_info,
    const void *alloc,
    uint64_t *out_surface) {
    if (inst != abi_marker_dev || create_info != abi_marker_mem || alloc != NULL || out_surface == NULL) {
        return -1;
    }
    *out_surface = UINT64_C(0x33445566778899aa);
    last_wsi_probe_mask |= (1u << 3);
    return 0;
}

uint32_t abi_test_get_physical_device_wayland_pres_support_khr(
    void *phys,
    uint32_t queue_family,
    void *display) {
    if (phys != abi_marker_dev || queue_family != UINT32_C(0x05060708) || display != abi_marker_img) {
        return 0;
    }
    last_wsi_probe_mask |= (1u << 4);
    return 1;
}

uint32_t abi_test_wsi_probe_mask(void) {
    return last_wsi_probe_mask;
}
