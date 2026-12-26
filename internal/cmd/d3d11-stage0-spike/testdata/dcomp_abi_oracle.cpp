/*
 * MSVC C++17 ABI oracle for DirectComposition (dcomp.h is C++-only and MSVC
 * reverses overloaded virtual method slots relative to Itanium ABI).
 * Link dcomp.lib uuid.lib on x64; compile with /std:c++17 /EHsc /c on arm64.
 */
#include <windows.h>
#include <dcomp.h>
#include <cstddef>
#include <cstdint>
#include <cstdio>
#include <type_traits>

static_assert(sizeof(void*) == 8, "64-bit target required");
static_assert(std::is_base_of_v<IUnknown, IDCompositionDevice>, "IDCompositionDevice inheritance");
static_assert(std::is_base_of_v<IUnknown, IDCompositionDevice2>, "IDCompositionDevice2 inheritance");
static_assert(std::is_base_of_v<IDCompositionDevice2, IDCompositionDesktopDevice>, "IDCompositionDesktopDevice inheritance");
static_assert(std::is_base_of_v<IUnknown, IDCompositionTarget>, "IDCompositionTarget inheritance");
static_assert(std::is_base_of_v<IUnknown, IDCompositionVisual>, "IDCompositionVisual inheritance");
static_assert(std::is_base_of_v<IDCompositionVisual, IDCompositionVisual2>, "IDCompositionVisual2 inheritance");

/* Compile-time export function signature checks. */
static_assert(std::is_same_v<decltype(&DCompositionCreateDevice), HRESULT (WINAPI *)(IDXGIDevice*, REFIID, void**)>, "DCompositionCreateDevice sig");
static_assert(std::is_same_v<decltype(&DCompositionCreateDevice2), HRESULT (WINAPI *)(IUnknown*, REFIID, void**)>, "DCompositionCreateDevice2 sig");

/* Compile-time member function signature checks (including overload disambiguation). */
static_assert(static_cast<HRESULT (STDMETHODCALLTYPE IDCompositionDevice::*)()>(&IDCompositionDevice::Commit) != nullptr, "v1 Commit sig");
static_assert(static_cast<HRESULT (STDMETHODCALLTYPE IDCompositionDevice::*)(HWND, BOOL, IDCompositionTarget**)>(&IDCompositionDevice::CreateTargetForHwnd) != nullptr, "v1 CreateTargetForHwnd sig");
static_assert(static_cast<HRESULT (STDMETHODCALLTYPE IDCompositionDevice::*)(IDCompositionVisual**)>(&IDCompositionDevice::CreateVisual) != nullptr, "v1 CreateVisual sig");

static_assert(static_cast<HRESULT (STDMETHODCALLTYPE IDCompositionDevice2::*)()>(&IDCompositionDevice2::Commit) != nullptr, "v2 Commit sig");
static_assert(static_cast<HRESULT (STDMETHODCALLTYPE IDCompositionDevice2::*)(IDCompositionVisual2**)>(&IDCompositionDevice2::CreateVisual) != nullptr, "v2 CreateVisual sig");
static_assert(static_cast<HRESULT (STDMETHODCALLTYPE IDCompositionDesktopDevice::*)(HWND, BOOL, IDCompositionTarget**)>(&IDCompositionDesktopDevice::CreateTargetForHwnd) != nullptr, "desktop CreateTargetForHwnd sig");

static_assert(static_cast<HRESULT (STDMETHODCALLTYPE IDCompositionTarget::*)(IDCompositionVisual*)>(&IDCompositionTarget::SetRoot) != nullptr, "Target.SetRoot sig");
static_assert(static_cast<HRESULT (STDMETHODCALLTYPE IDCompositionVisual::*)(IUnknown*)>(&IDCompositionVisual::SetContent) != nullptr, "Visual.SetContent sig");

/* Verify scalar-float overloads exist so our Go whitelist keeps them forbidden. */
static_assert(static_cast<HRESULT (STDMETHODCALLTYPE IDCompositionVisual::*)(float)>(&IDCompositionVisual::SetOffsetX) != nullptr, "SetOffsetX(float)");
static_assert(static_cast<HRESULT (STDMETHODCALLTYPE IDCompositionVisual::*)(float)>(&IDCompositionVisual::SetOffsetY) != nullptr, "SetOffsetY(float)");

struct FakeVtable {
	virtual int32_t s0() { return 0; }
	virtual int32_t s1() { return 1; }
	virtual int32_t s2() { return 2; }
	virtual int32_t s3() { return 3; }
	virtual int32_t s4() { return 4; }
	virtual int32_t s5() { return 5; }
	virtual int32_t s6() { return 6; }
	virtual int32_t s7() { return 7; }
	virtual int32_t s8() { return 8; }
	virtual int32_t s9() { return 9; }
	virtual int32_t s10() { return 10; }
	virtual int32_t s11() { return 11; }
	virtual int32_t s12() { return 12; }
	virtual int32_t s13() { return 13; }
	virtual int32_t s14() { return 14; }
	virtual int32_t s15() { return 15; }
	virtual int32_t s16() { return 16; }
	virtual int32_t s17() { return 17; }
	virtual int32_t s18() { return 18; }
	virtual int32_t s19() { return 19; }
	virtual int32_t s20() { return 20; }
	virtual int32_t s21() { return 21; }
	virtual int32_t s22() { return 22; }
	virtual int32_t s23() { return 23; }
	virtual int32_t s24() { return 24; }
	virtual int32_t s25() { return 25; }
	virtual int32_t s26() { return 26; }
	virtual int32_t s27() { return 27; }
	virtual int32_t s28() { return 28; }
	virtual int32_t s29() { return 29; }
	virtual int32_t s30() { return 30; }
	virtual int32_t s31() { return 31; }
	virtual ~FakeVtable() = default;
};

static void print_guid(const char* name, const GUID& g, bool trailing_comma) {
	std::printf("    \"%s\": \"%08lx-%04x-%04x-%02x%02x-%02x%02x%02x%02x%02x%02x\"%s\n",
		name,
		static_cast<unsigned long>(g.Data1),
		static_cast<unsigned>(g.Data2),
		static_cast<unsigned>(g.Data3),
		static_cast<unsigned>(g.Data4[0]), static_cast<unsigned>(g.Data4[1]),
		static_cast<unsigned>(g.Data4[2]), static_cast<unsigned>(g.Data4[3]),
		static_cast<unsigned>(g.Data4[4]), static_cast<unsigned>(g.Data4[5]),
		static_cast<unsigned>(g.Data4[6]), static_cast<unsigned>(g.Data4[7]),
		trailing_comma ? "," : "");
}

int main() {
	FakeVtable fake;
	auto* d1 = reinterpret_cast<IDCompositionDevice*>(&fake);
	auto* dd = reinterpret_cast<IDCompositionDesktopDevice*>(&fake);
	auto* tgt = reinterpret_cast<IDCompositionTarget*>(&fake);
	auto* vis = reinterpret_cast<IDCompositionVisual*>(&fake);

	IDCompositionTarget* dummyTarget = nullptr;
	IDCompositionVisual* dummyVisual = nullptr;
	IDCompositionVisual2* dummyVisual2 = nullptr;

	int32_t d1Commit = static_cast<int32_t>(d1->Commit());
	int32_t d1CreateTarget = static_cast<int32_t>(d1->CreateTargetForHwnd(nullptr, FALSE, &dummyTarget));
	int32_t d1CreateVisual = static_cast<int32_t>(d1->CreateVisual(&dummyVisual));

	int32_t ddCommit = static_cast<int32_t>(dd->Commit());
	int32_t ddCreateVisual = static_cast<int32_t>(dd->CreateVisual(&dummyVisual2));
	int32_t ddCreateTarget = static_cast<int32_t>(dd->CreateTargetForHwnd(nullptr, FALSE, &dummyTarget));

	int32_t tgtSetRoot = static_cast<int32_t>(tgt->SetRoot(nullptr));
	int32_t visSetContent = static_cast<int32_t>(vis->SetContent(nullptr));

	std::printf("{\n");
	std::printf("  \"slots\": {\n");
	std::printf("    \"IDCompositionDevice.Commit\": %d,\n", d1Commit);
	std::printf("    \"IDCompositionDevice.CreateTargetForHwnd\": %d,\n", d1CreateTarget);
	std::printf("    \"IDCompositionDevice.CreateVisual\": %d,\n", d1CreateVisual);
	std::printf("    \"IDCompositionDesktopDevice.Commit\": %d,\n", ddCommit);
	std::printf("    \"IDCompositionDesktopDevice.CreateVisual\": %d,\n", ddCreateVisual);
	std::printf("    \"IDCompositionDesktopDevice.CreateTargetForHwnd\": %d,\n", ddCreateTarget);
	std::printf("    \"IDCompositionTarget.SetRoot\": %d,\n", tgtSetRoot);
	std::printf("    \"IDCompositionVisual.SetContent\": %d\n", visSetContent);
	std::printf("  },\n");
	std::printf("  \"iids\": {\n");
	print_guid("IDCompositionDevice", __uuidof(IDCompositionDevice), true);
	print_guid("IDCompositionDevice2", __uuidof(IDCompositionDevice2), true);
	print_guid("IDCompositionDesktopDevice", __uuidof(IDCompositionDesktopDevice), true);
	print_guid("IDCompositionTarget", __uuidof(IDCompositionTarget), true);
	print_guid("IDCompositionVisual", __uuidof(IDCompositionVisual), false);
	std::printf("  }\n");
	std::printf("}\n");
	return 0;
}
