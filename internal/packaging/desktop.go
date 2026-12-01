package packaging

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func (b *builder) linux() (Artifact, error) {
	binary := filepath.Join(b.work, b.metadata.Name)
	if err := b.compile(binary, map[string]string{"GOOS": "linux", "GOARCH": b.request.Arch, "CGO_ENABLED": "1"}); err != nil {
		return Artifact{}, err
	}
	desktop := filepath.Join(b.work, b.metadata.Name+".desktop")
	entry := fmt.Sprintf("[Desktop Entry]\nType=Application\nName=%s\nComment=%s\nExec=/usr/bin/%s\nIcon=%s\nTerminal=false\nCategories=Utility;\n", b.metadata.Name, b.metadata.Description, b.metadata.Name, b.metadata.Name)
	if err := writeFile(desktop, []byte(entry)); err != nil {
		return Artifact{}, err
	}
	config := map[string]any{"name": b.metadata.Name, "arch": b.request.Arch, "platform": "linux", "version": b.metadata.Version,
		"maintainer": b.metadata.Company, "description": b.metadata.Description, "depends": []string{"libgtk-4-1", "libwebkitgtk-6.0-4"},
		"contents": []map[string]any{
			{"src": binary, "dst": "/usr/bin/" + b.metadata.Name, "file_info": map[string]any{"mode": 0755}},
			{"src": desktop, "dst": "/usr/share/applications/" + b.metadata.Name + ".desktop"},
			{"src": filepath.Join(b.root, filepath.FromSlash(b.metadata.Icon)), "dst": "/usr/share/icons/hicolor/512x512/apps/" + b.metadata.Name + ".png"},
		}}
	data, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return Artifact{}, err
	}
	configPath := filepath.Join(b.work, "nfpm.json")
	if err := writeFile(configPath, data); err != nil {
		return Artifact{}, err
	}
	if err := b.run(b.root, nil, b.wails, "tool", "package", "-name", b.filename(), "-format", "deb", "-config", configPath, "-out", b.work); err != nil {
		return Artifact{}, err
	}
	return b.collect(filepath.Join(b.work, b.filename()+".deb"), ".deb", "deb", "unsigned")
}

func (b *builder) darwin() (Artifact, error) {
	imageRoot := filepath.Join(b.work, "image")
	bundle := filepath.Join(imageRoot, b.metadata.Name+".app")
	binary := filepath.Join(bundle, "Contents", "MacOS", b.metadata.Name)
	if err := os.MkdirAll(filepath.Dir(binary), 0755); err != nil {
		return Artifact{}, err
	}
	if err := b.compile(binary, map[string]string{"GOOS": "darwin", "GOARCH": b.request.Arch, "CGO_ENABLED": "1"}); err != nil {
		return Artifact{}, err
	}
	for source, destination := range map[string]string{
		filepath.Join(b.assets, "darwin", "Info.plist"): filepath.Join(bundle, "Contents", "Info.plist"),
		filepath.Join(b.assets, "darwin", "icons.icns"): filepath.Join(bundle, "Contents", "Resources", "icons.icns"),
	} {
		if err := copyFile(source, destination, 0644); err != nil {
			return Artifact{}, err
		}
	}
	// Wails' generated default Assets.car is not our application icon. The
	// bundle ships our generated ICNS and must not reference that default asset.
	if err := b.run(b.root, nil, "/usr/libexec/PlistBuddy", "-c", "Delete :CFBundleIconName", filepath.Join(bundle, "Contents", "Info.plist")); err != nil {
		return Artifact{}, err
	}
	// Default packages have no developer certificate. The app's actual ad-hoc
	// signature and the unsigned DMG container are reported independently.
	if err := b.run(b.root, nil, "codesign", "--force", "--sign", "-", bundle); err != nil {
		return Artifact{}, err
	}
	if err := b.run(b.root, nil, "codesign", "--verify", "--deep", "--strict", bundle); err != nil {
		return Artifact{}, err
	}
	if err := os.Symlink("/Applications", filepath.Join(imageRoot, "Applications")); err != nil {
		return Artifact{}, err
	}
	output := filepath.Join(b.work, b.filename()+".dmg")
	if err := b.run(b.root, nil, "hdiutil", "create", "-volname", b.metadata.Name, "-srcfolder", imageRoot, "-format", "UDZO", output); err != nil {
		return Artifact{}, err
	}
	if err := b.run(b.root, nil, "hdiutil", "verify", output); err != nil {
		return Artifact{}, err
	}
	artifact, err := b.collect(output, ".dmg", "dmg", "unsigned")
	artifact.ApplicationSigning = "ad-hoc"
	return artifact, err
}

func (b *builder) windows() (Artifact, error) {
	binDir := filepath.Join(b.work, "bin")
	if err := os.MkdirAll(binDir, 0755); err != nil {
		return Artifact{}, err
	}
	resource := filepath.Join(b.work, "native_windows_"+b.request.Arch+".syso")
	if err := b.run(b.root, nil, b.wails, "generate", "syso", "-arch", b.request.Arch,
		"-icon", filepath.Join(b.assets, "windows", "icon.ico"), "-manifest", filepath.Join(b.assets, "windows", "wails.exe.manifest"),
		"-info", filepath.Join(b.assets, "windows", "info.json"), "-out", resource); err != nil {
		return Artifact{}, err
	}
	// Go 1.26 discovers overlay-only .syso files but its archive packer opens
	// their physical path. Use an exclusive file in the real main package.
	// Never overwrite an application-owned file, and retain unexpected edits.
	physical := filepath.Join(b.root, "cmd", "native", "gorazana_native_windows_"+b.request.Arch+".syso")
	cleanup, err := stageResource(resource, physical)
	if err != nil {
		return Artifact{}, err
	}
	binary := filepath.Join(binDir, b.metadata.Name+".exe")
	buildErr := b.compile(binary, map[string]string{"GOOS": "windows", "GOARCH": b.request.Arch, "CGO_ENABLED": "0"})
	if err := errors.Join(buildErr, cleanup()); err != nil {
		return Artifact{}, err
	}
	nsis := filepath.Join(b.assets, "windows", "nsis")
	if err := b.run(b.root, nil, b.wails, "generate", "webview2bootstrapper", "-dir", nsis); err != nil {
		return Artifact{}, err
	}
	// Uninstallation removes the application, never the private Native store.
	project := filepath.Join(nsis, "project.nsi")
	if err := replaceOnce(project, "    RMDir /r \"$AppData\\${PRODUCT_EXECUTABLE}\" # Remove the WebView2 DataPath", "    # Native per-installation settings and data are preserved."); err != nil {
		return Artifact{}, err
	}
	flag := "-DARG_WAILS_" + strings.ToUpper(b.request.Arch) + "_BINARY=" + binary
	if err := b.run(nsis, nil, "makensis", "-DWAILS_INSTALL_SCOPE=user", "-DREQUEST_EXECUTION_LEVEL=user", flag, "project.nsi"); err != nil {
		return Artifact{}, err
	}
	return b.collect(filepath.Join(binDir, b.metadata.Name+"-"+b.request.Arch+"-installer.exe"), "-installer.exe", "nsis", "unsigned")
}

func stageResource(source, destination string) (func() error, error) {
	if _, err := regularFile(source); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(source)
	if err != nil {
		return nil, err
	}
	file, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
	if err != nil {
		return nil, fmt.Errorf("cannot exclusively stage Native resource %s: %w", destination, err)
	}
	identity, statErr := file.Stat()
	_, writeErr := file.Write(data)
	if err := errors.Join(statErr, writeErr, file.Close()); err != nil {
		_ = os.Remove(destination)
		return nil, err
	}
	digest := sha256.Sum256(data)
	return func() error {
		current, err := os.Lstat(destination)
		if err != nil {
			return err
		}
		if !current.Mode().IsRegular() || !os.SameFile(identity, current) {
			return fmt.Errorf("Native resource was replaced; retained %s", destination)
		}
		data, err := os.ReadFile(destination)
		if err != nil {
			return err
		}
		if sha256.Sum256(data) != digest {
			return fmt.Errorf("Native resource was edited; retained %s", destination)
		}
		return os.Remove(destination)
	}, nil
}

func replaceOnce(name, old, replacement string) error {
	data, err := os.ReadFile(name)
	if err != nil {
		return err
	}
	if strings.Count(string(data), old) != 1 {
		return fmt.Errorf("pinned Wails %s template does not match the Native adapter: %s", WailsVersion, filepath.Base(name))
	}
	return os.WriteFile(name, []byte(strings.Replace(string(data), old, replacement, 1)), 0644)
}
