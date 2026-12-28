//go:build windows

package app

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"unsafe"

	"thinkbook-tools/internal/hw"
)

func TestWin32MenuStructSizes(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) == 8 {
		if got := unsafe.Sizeof(menuItemInfo{}); got != 80 {
			t.Fatalf("sizeof(menuItemInfo) = %d, want 80 on amd64", got)
		}
		if got := unsafe.Sizeof(menuInfo{}); got != 40 {
			t.Fatalf("sizeof(menuInfo) = %d, want 40 on amd64", got)
		}
	}
}

func TestIconRenderAndHandles(t *testing.T) {
	for _, sz := range []int{16, 24, 32} {
		hApp := CreateAppIcon(sz)
		if hApp == 0 {
			t.Fatalf("CreateAppIcon(%d) returned 0", sz)
		}
		DestroyIconHandle(hApp)

		hAppBmp := CreateAppMenuBitmap(sz)
		if hAppBmp == 0 {
			t.Fatalf("CreateAppMenuBitmap(%d) returned 0", sz)
		}
		DestroyBitmapHandle(hAppBmp)

		for _, cm := range []hw.ChargeMode{hw.ModeConservation, hw.ModeNormal, hw.ModeRapid, hw.ModeUnknown} {
			hBmp := CreateChargeMenuBitmap(cm, sz)
			if hBmp == 0 {
				t.Fatalf("CreateChargeMenuBitmap(%v, %d) returned 0", cm, sz)
			}
			DestroyBitmapHandle(hBmp)
		}

		for _, pm := range []hw.PerfMode{hw.PerfQuiet, hw.PerfBalanced, hw.PerfPerformance, hw.PerfUnknown} {
			hBmp := CreatePerfMenuBitmap(pm, sz)
			if hBmp == 0 {
				t.Fatalf("CreatePerfMenuBitmap(%v, %d) returned 0", pm, sz)
			}
			DestroyBitmapHandle(hBmp)
		}

		for _, hc := range []struct {
			pct float64
			ok  bool
		}{
			{100.0, true},
			{78.5, true},
			{62.0, true},
			{0, false},
		} {
			hBmp := CreateBatteryHealthMenuBitmap(hc.pct, hc.ok, sz)
			if hBmp == 0 {
				t.Fatalf("CreateBatteryHealthMenuBitmap(%.1f, %v, %d) returned 0", hc.pct, hc.ok, sz)
			}
			DestroyBitmapHandle(hBmp)
		}
	}
}

const appManifestXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<assembly xmlns="urn:schemas-microsoft-com:asm.v1" manifestVersion="1.0">
  <assemblyIdentity version="1.0.0.0" processorArchitecture="amd64" name="ThinkBookTools" type="win32"/>
  <description>ThinkBook Tools - Charge and Performance Control Tray</description>
  <dependency>
    <dependentAssembly>
      <assemblyIdentity type="win32" name="Microsoft.Windows.Common-Controls" version="6.0.0.0" processorArchitecture="*" publicKeyToken="6595b64144ccf1df" language="*"/>
    </dependentAssembly>
  </dependency>
  <compatibility xmlns="urn:schemas-microsoft-com:compatibility.v1">
    <application>
      <supportedOS Id="{8e0f7a12-bfb3-4fe8-b9a5-48fd50a15a9a}"/>
      <supportedOS Id="{1f676c76-80e1-4239-95bb-83d0f6d0da78}"/>
      <supportedOS Id="{4a2f28e3-53b9-4441-ba9c-d69d4a4a6e38}"/>
      <supportedOS Id="{35138b9a-5d96-4fbd-8e2d-a2440225f93a}"/>
      <supportedOS Id="{e2011457-1546-43c5-a5fe-008deee3d3f0}"/>
    </application>
  </compatibility>
  <application xmlns="urn:schemas-microsoft-com:asm.v3">
    <windowsSettings>
      <dpiAware xmlns="http://schemas.microsoft.com/SMI/2005/WindowsSettings">true/pm</dpiAware>
      <dpiAwareness xmlns="http://schemas.microsoft.com/SMI/2016/WindowsSettings">PerMonitorV2, PerMonitor</dpiAwareness>
    </windowsSettings>
  </application>
</assembly>
`

// buildAppIconSysoAMD64 生成标准 Windows x64 COFF .rsrc 目标文件，包含 16/24/32/48/64/256px 应用图标与 ComCtl32 v6 + PerMonitorV2 清单。
func buildAppIconSysoAMD64() ([]byte, error) {
	sizes := []int{16, 24, 32, 48, 64, 256}
	n := len(sizes)

	iconPNGs := make([][]byte, n)
	for i, sz := range sizes {
		img := image.NewNRGBA(image.Rect(0, 0, sz, sz))
		drawAppIconFile(img)
		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err != nil {
			return nil, err
		}
		iconPNGs[i] = buf.Bytes()
	}

	// 构建 RT_GROUP_ICON 负载 (GRPICONDIR + N * GRPICONDIRENTRY)
	var grp bytes.Buffer
	binary.Write(&grp, binary.LittleEndian, uint16(0)) // idReserved
	binary.Write(&grp, binary.LittleEndian, uint16(1)) // idType = ICON
	binary.Write(&grp, binary.LittleEndian, uint16(n)) // idCount
	for i, sz := range sizes {
		dim := byte(sz)
		if sz >= 256 {
			dim = 0
		}
		grp.WriteByte(dim)                                                // bWidth
		grp.WriteByte(dim)                                                // bHeight
		grp.WriteByte(0)                                                  // bColorCount
		grp.WriteByte(0)                                                  // bReserved
		binary.Write(&grp, binary.LittleEndian, uint16(1))                // wPlanes
		binary.Write(&grp, binary.LittleEndian, uint16(32))               // wBitCount
		binary.Write(&grp, binary.LittleEndian, uint32(len(iconPNGs[i]))) // dwBytesInRes
		binary.Write(&grp, binary.LittleEndian, uint16(i+1))              // nID
	}
	grpBytes := grp.Bytes()
	manifestBytes := []byte(appManifestXML)

	// 计算 .rsrc 内部偏移布局
	// 1. Root directory: 16 + 3*8 = 40 (Types: 3=RT_ICON, 14=RT_GROUP_ICON, 24=RT_MANIFEST)
	rootOff := uint32(0)
	// 2. Type 3 (RT_ICON) dir: 16 + n*8
	iconDirOff := rootOff + 40
	// 3. Type 14 (RT_GROUP_ICON) dir: 16 + 1*8 = 24
	grpDirOff := iconDirOff + uint32(16+n*8)
	// 4. Type 24 (RT_MANIFEST) dir: 16 + 1*8 = 24
	manifestDirOff := grpDirOff + 24
	// 5. Language dirs: n for RT_ICON + 1 for RT_GROUP_ICON + 1 for RT_MANIFEST, each 24 bytes
	langDirsBase := manifestDirOff + 24
	grpLangOff := langDirsBase + uint32(n*24)
	manifestLangOff := grpLangOff + 24
	// 6. Data entries: n for RT_ICON + 1 for RT_GROUP_ICON + 1 for RT_MANIFEST, each 16 bytes
	dataEntriesBase := manifestLangOff + 24
	grpDataEntryOff := dataEntriesBase + uint32(n*16)
	manifestDataEntryOff := grpDataEntryOff + 16
	// 7. Payloads (4-byte aligned)
	payloadCursor := manifestDataEntryOff + 16

	iconPayloadOffs := make([]uint32, n)
	for i := 0; i < n; i++ {
		iconPayloadOffs[i] = payloadCursor
		payloadCursor += align4(uint32(len(iconPNGs[i])))
	}
	grpPayloadOff := payloadCursor
	payloadCursor += align4(uint32(len(grpBytes)))
	manifestPayloadOff := payloadCursor
	payloadCursor += align4(uint32(len(manifestBytes)))

	var rsrc bytes.Buffer
	writeDirHeader := func(numIDEntries uint16) {
		binary.Write(&rsrc, binary.LittleEndian, uint32(0)) // Characteristics
		binary.Write(&rsrc, binary.LittleEndian, uint32(0)) // TimeDateStamp
		binary.Write(&rsrc, binary.LittleEndian, uint16(0)) // MajorVersion
		binary.Write(&rsrc, binary.LittleEndian, uint16(0)) // MinorVersion
		binary.Write(&rsrc, binary.LittleEndian, uint16(0)) // NumberOfNamedEntries
		binary.Write(&rsrc, binary.LittleEndian, numIDEntries)
	}
	writeDirEntry := func(id uint32, offset uint32, isDir bool) {
		binary.Write(&rsrc, binary.LittleEndian, id)
		if isDir {
			offset |= 0x80000000
		}
		binary.Write(&rsrc, binary.LittleEndian, offset)
	}

	// Root directory (entries sorted ascending by ID: 3, 14, 24)
	writeDirHeader(3)
	writeDirEntry(3, iconDirOff, true)
	writeDirEntry(14, grpDirOff, true)
	writeDirEntry(24, manifestDirOff, true)

	// RT_ICON name directory (IDs 1..n)
	writeDirHeader(uint16(n))
	for i := 0; i < n; i++ {
		writeDirEntry(uint32(i+1), langDirsBase+uint32(i*24), true)
	}

	// RT_GROUP_ICON name directory (ID 1)
	writeDirHeader(1)
	writeDirEntry(1, grpLangOff, true)

	// RT_MANIFEST name directory (ID 1 = CREATEPROCESS_MANIFEST_RESOURCE_ID)
	writeDirHeader(1)
	writeDirEntry(1, manifestLangOff, true)

	// Language directories (0x0409 en-US)
	for i := 0; i < n; i++ {
		writeDirHeader(1)
		writeDirEntry(0x0409, dataEntriesBase+uint32(i*16), false)
	}
	writeDirHeader(1)
	writeDirEntry(0x0409, grpDataEntryOff, false)
	writeDirHeader(1)
	writeDirEntry(0x0409, manifestDataEntryOff, false)

	// Data entries + relocations (IMAGE_REL_AMD64_ADDR32NB = 3)
	var relocOffs []uint32
	for i := 0; i < n; i++ {
		relocOffs = append(relocOffs, uint32(rsrc.Len()))
		binary.Write(&rsrc, binary.LittleEndian, iconPayloadOffs[i])
		binary.Write(&rsrc, binary.LittleEndian, uint32(len(iconPNGs[i])))
		binary.Write(&rsrc, binary.LittleEndian, uint32(0))
		binary.Write(&rsrc, binary.LittleEndian, uint32(0))
	}
	relocOffs = append(relocOffs, uint32(rsrc.Len()))
	binary.Write(&rsrc, binary.LittleEndian, grpPayloadOff)
	binary.Write(&rsrc, binary.LittleEndian, uint32(len(grpBytes)))
	binary.Write(&rsrc, binary.LittleEndian, uint32(0))
	binary.Write(&rsrc, binary.LittleEndian, uint32(0))

	relocOffs = append(relocOffs, uint32(rsrc.Len()))
	binary.Write(&rsrc, binary.LittleEndian, manifestPayloadOff)
	binary.Write(&rsrc, binary.LittleEndian, uint32(len(manifestBytes)))
	binary.Write(&rsrc, binary.LittleEndian, uint32(0))
	binary.Write(&rsrc, binary.LittleEndian, uint32(0))

	// Payloads
	writePadded := func(p []byte) {
		rsrc.Write(p)
		for rem := len(p) % 4; rem != 0 && rem < 4; rem++ {
			rsrc.WriteByte(0)
		}
	}
	for i := 0; i < n; i++ {
		writePadded(iconPNGs[i])
	}
	writePadded(grpBytes)
	writePadded(manifestBytes)

	rsrcBytes := rsrc.Bytes()
	const (
		fileHeaderSize = 20
		secHeaderSize  = 40
		rawDataPtr     = fileHeaderSize + secHeaderSize
	)
	relocPtr := uint32(rawDataPtr + len(rsrcBytes))
	symPtr := relocPtr + uint32(len(relocOffs)*10)

	var coff bytes.Buffer
	// COFF File Header (amd64)
	binary.Write(&coff, binary.LittleEndian, uint16(0x8664)) // Machine = AMD64
	binary.Write(&coff, binary.LittleEndian, uint16(1))      // NumberOfSections
	binary.Write(&coff, binary.LittleEndian, uint32(0))      // TimeDateStamp
	binary.Write(&coff, binary.LittleEndian, symPtr)         // PointerToSymbolTable
	binary.Write(&coff, binary.LittleEndian, uint32(1))      // NumberOfSymbols
	binary.Write(&coff, binary.LittleEndian, uint16(0))      // SizeOfOptionalHeader
	binary.Write(&coff, binary.LittleEndian, uint16(0))      // Characteristics

	// Section Header (.rsrc)
	coff.Write([]byte{'.', 'r', 's', 'r', 'c', 0, 0, 0})
	binary.Write(&coff, binary.LittleEndian, uint32(0))              // VirtualSize
	binary.Write(&coff, binary.LittleEndian, uint32(0))              // VirtualAddress
	binary.Write(&coff, binary.LittleEndian, uint32(len(rsrcBytes))) // SizeOfRawData
	binary.Write(&coff, binary.LittleEndian, uint32(rawDataPtr))     // PointerToRawData
	binary.Write(&coff, binary.LittleEndian, relocPtr)               // PointerToRelocations
	binary.Write(&coff, binary.LittleEndian, uint32(0))              // PointerToLinenumbers
	binary.Write(&coff, binary.LittleEndian, uint16(len(relocOffs))) // NumberOfRelocations
	binary.Write(&coff, binary.LittleEndian, uint16(0))              // NumberOfLinenumbers
	binary.Write(&coff, binary.LittleEndian, uint32(0x40000040))     // CNT_INITIALIZED_DATA | MEM_READ

	// .rsrc raw data
	coff.Write(rsrcBytes)

	// Relocations (10 bytes each)
	for _, off := range relocOffs {
		binary.Write(&coff, binary.LittleEndian, off)       // VirtualAddress
		binary.Write(&coff, binary.LittleEndian, uint32(0)) // SymbolTableIndex (.rsrc)
		binary.Write(&coff, binary.LittleEndian, uint16(3)) // IMAGE_REL_AMD64_ADDR32NB
	}

	// Symbol table (1 entry = 18 bytes): .rsrc section symbol
	coff.Write([]byte{'.', 'r', 's', 'r', 'c', 0, 0, 0})
	binary.Write(&coff, binary.LittleEndian, uint32(0)) // Value
	binary.Write(&coff, binary.LittleEndian, int16(1))  // SectionNumber (1-based)
	binary.Write(&coff, binary.LittleEndian, uint16(0)) // Type
	coff.WriteByte(3)                                   // StorageClass = STATIC
	coff.WriteByte(0)                                   // NumberOfAuxSymbols

	// String table (4 bytes: size only)
	binary.Write(&coff, binary.LittleEndian, uint32(4))

	return coff.Bytes(), nil
}

func align4(n uint32) uint32 {
	return (n + 3) &^ 3
}

func TestAppIconSyso(t *testing.T) {
	data, err := buildAppIconSysoAMD64()
	if err != nil {
		t.Fatalf("buildAppIconSysoAMD64 failed: %v", err)
	}
	if len(data) < 256 {
		t.Fatalf("unexpectedly small syso: %d bytes", len(data))
	}
	if os.Getenv("GENERATE_SYSO") == "1" {
		_, thisFile, _, ok := runtime.Caller(0)
		if !ok {
			t.Fatalf("locate icon_test.go failed")
		}
		sysoPath := filepath.Join(filepath.Dir(thisFile), "..", "..", "resource_windows_amd64.syso")
		if err := os.WriteFile(sysoPath, data, 0644); err != nil {
			t.Fatalf("write resource_windows_amd64.syso failed: %v", err)
		}
		t.Logf("wrote %s (%d bytes)", sysoPath, len(data))
	}
}
