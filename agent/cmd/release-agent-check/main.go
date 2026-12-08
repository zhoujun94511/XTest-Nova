package main

import (
	"bytes"
	"debug/buildinfo"
	"debug/dwarf"
	"debug/elf"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/zhoujun94511/xtest-nova/agent/internal/runtimebundle"
)

func verify(image []byte, arch string, assets map[string][]byte) error {
	file, err := elf.NewFile(bytes.NewReader(image))
	if err != nil {
		return err
	}
	machine, class := elf.EM_AARCH64, elf.ELFCLASS64
	if arch == "arm" {
		machine, class = elf.EM_ARM, elf.ELFCLASS32
	}
	if file.Machine != machine || file.Class != class || file.Data != elf.ELFDATA2LSB || file.Type != elf.ET_EXEC {
		return fmt.Errorf("unexpected ELF target %s/%s for %s", file.Machine, file.Class, arch)
	}
	for _, segment := range file.Progs {
		if segment.Type == elf.PT_LOAD && (segment.Align < 16384 || segment.Align&(segment.Align-1) != 0 || segment.Off%segment.Align != segment.Vaddr%segment.Align) {
			return fmt.Errorf("invalid Android PT_LOAD alignment %#x at offset %#x", segment.Align, segment.Off)
		}
	}
	if err := verifySourceLine(file); err != nil {
		return fmt.Errorf("Agent debug information: %w", err)
	}
	info, err := buildinfo.Read(bytes.NewReader(image))
	if err != nil {
		return err
	}
	if info.Path != "github.com/zhoujun94511/xtest-nova/agent/cmd/xtest-nova-agent" {
		return fmt.Errorf("unexpected main package %q", info.Path)
	}
	settings := map[string]string{}
	for _, item := range info.Settings {
		settings[item.Key] = item.Value
	}
	if settings["GOOS"] != "linux" || settings["GOARCH"] != arch || settings["CGO_ENABLED"] != "0" || (arch == "arm" && strings.Split(settings["GOARM"], ",")[0] != "7") {
		return fmt.Errorf("unexpected Go build settings for %s", arch)
	}
	for name, payload := range assets {
		found := false
		for _, segment := range file.Progs {
			if segment.Type != elf.PT_LOAD || segment.Flags&elf.PF_R == 0 {
				continue
			}
			if segment.Off > uint64(len(image)) || segment.Filesz > uint64(len(image))-segment.Off {
				return fmt.Errorf("truncated load segment")
			}
			if bytes.Contains(image[segment.Off:segment.Off+segment.Filesz], payload) {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("embedded bytes missing or changed: %s", name)
		}
	}
	return nil
}

// Resolve an application frame in the deliverable itself. The ELF symbol
// table and DWARF are used by offline tools, and Go keeps its own PC table.
func verifySourceLine(file *elf.File) error {
	if pc := file.Section(".gopclntab"); pc == nil || pc.Size == 0 {
		return fmt.Errorf("missing Go PC table")
	}
	symbols, err := file.Symbols()
	if err != nil {
		return err
	}
	for _, sym := range symbols {
		if sym.Name != "main.main" {
			continue
		}
		data, err := file.DWARF()
		if err != nil {
			return err
		}
		unit, err := data.Reader().SeekPC(sym.Value)
		if err != nil {
			return err
		}
		lines, err := data.LineReader(unit)
		if err != nil {
			return err
		}
		if lines == nil {
			return fmt.Errorf("main.main has no DWARF line table")
		}
		var line dwarf.LineEntry
		if err := lines.SeekPC(sym.Value, &line); err != nil {
			return err
		}
		if line.File == nil || !strings.HasSuffix(line.File.Name, "/cmd/xtest-nova-agent/main.go") || line.Line < 1 {
			return fmt.Errorf("main.main has no valid application source location")
		}
		return nil
	}
	return fmt.Errorf("main.main missing from symbol table")
}

func loadBundleAssetsForArch(arch string) (map[string][]byte, error) {
	manifestName := "manifest-arm64.json"
	if arch == "arm" {
		manifestName = "manifest-armv7.json"
	}
	assetsDir := filepath.Join("internal", "runtimebundle", "assets")
	manifestBytes, err := os.ReadFile(filepath.Join(assetsDir, manifestName))
	if err != nil {
		return nil, err
	}
	var manifest runtimebundle.Manifest
	if err := json.Unmarshal(manifestBytes, &manifest); err != nil {
		return nil, err
	}
	assets := map[string][]byte{manifestName: manifestBytes}
	for _, c := range manifest.Components {
		data, err := os.ReadFile(filepath.Join(assetsDir, c.File))
		if err != nil {
			return nil, err
		}
		assets[c.File] = data
	}
	return assets, nil
}

func run(paths []string) error {
	if len(paths) != 2 {
		return fmt.Errorf("usage: release-agent-check ARM64_AGENT ARMV7_AGENT")
	}
	for i, arch := range []string{"arm64", "arm"} {
		assets, err := loadBundleAssetsForArch(arch)
		if err != nil {
			return fmt.Errorf("load bundle for %s: %w", arch, err)
		}
		blob, err := os.ReadFile(paths[i])
		if err != nil {
			return err
		}
		if err := verify(blob, arch, assets); err != nil {
			return fmt.Errorf("%s: %w", paths[i], err)
		}
	}
	return nil
}
func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println("Verified both Agent ELF targets, build settings, embedded manifest and four runtime components")
}
