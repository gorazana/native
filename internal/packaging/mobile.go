package packaging

import (
	"archive/zip"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
)

func (b *builder) android() (Artifact, error) {
	project := filepath.Join(b.assets, "android")
	// Wails 3.0.0 ships AGP 8.7.3. Use its documented Gradle 8.9 pairing,
	// with the distribution checksum, instead of the generic 9.2.1 wrapper.
	if err := replaceOnce(filepath.Join(project, "gradle", "wrapper", "gradle-wrapper.properties"),
		"gradle-9.2.1-bin.zip", "gradle-8.9-bin.zip\ndistributionSha256Sum=d725d707bfabd4dfdc958c624003b3c80accc03f7037b5122c4b1d0ef15cecab"); err != nil {
		return Artifact{}, err
	}
	java := filepath.Join(project, "app", "src", "main", "java", "com", "wails", "app")
	// Keep the upstream Java namespace for its exported JNI symbols. The
	// Android applicationId is a separate stable identifier for installation.
	if err := replaceOnce(filepath.Join(project, "app", "build.gradle"), `applicationId "com.wails.app"`, `applicationId "`+b.mobileID()+`"`); err != nil {
		return Artifact{}, err
	}
	versionCode, err := androidVersionCode(b.metadata.Version)
	if err != nil {
		return Artifact{}, err
	}
	if err := replaceOnce(filepath.Join(project, "app", "build.gradle"), "        versionCode 1", fmt.Sprintf("        versionCode %d", versionCode)); err != nil {
		return Artifact{}, err
	}
	if err := replaceOnce(filepath.Join(project, "app", "build.gradle"), `versionName "1.0"`, `versionName "`+b.metadata.Version+`"`); err != nil {
		return Artifact{}, err
	}
	if err := replaceOnce(filepath.Join(java, "MainActivity.java"), "        bridge = new WailsBridge(this);", "        NativeStorage.prepare(this);\n        bridge = new WailsBridge(this);"); err != nil {
		return Artifact{}, err
	}
	if err := copyFile(filepath.Join(b.root, "build", "native", "android", "NativeStorage.java"), filepath.Join(java, "NativeStorage.java"), 0644); err != nil {
		return Artifact{}, err
	}
	icon := filepath.Join(b.root, filepath.FromSlash(b.metadata.Icon))
	for density, size := range map[string]int{"mdpi": 48, "hdpi": 72, "xhdpi": 96, "xxhdpi": 144, "xxxhdpi": 192} {
		for _, name := range []string{"ic_launcher.png", "ic_launcher_round.png"} {
			if err := resizePNG(icon, filepath.Join(project, "app", "src", "main", "res", "mipmap-"+density, name), size, false); err != nil {
				return Artifact{}, err
			}
		}
	}
	if err := replaceOnce(filepath.Join(project, "app", "src", "main", "res", "values", "strings.xml"), "Wails App", b.metadata.Name); err != nil {
		return Artifact{}, err
	}
	sdk := os.Getenv("ANDROID_HOME")
	if sdk == "" {
		sdk = os.Getenv("ANDROID_SDK_ROOT")
	}
	if !filepath.IsAbs(sdk) {
		return Artifact{}, errors.New("Android packaging requires an absolute ANDROID_HOME or ANDROID_SDK_ROOT")
	}
	ndk := os.Getenv("ANDROID_NDK_HOME")
	if ndk == "" {
		entries, err := os.ReadDir(filepath.Join(sdk, "ndk"))
		if err != nil {
			return Artifact{}, fmt.Errorf("Android NDK not found: %w", err)
		}
		var versions []string
		for _, entry := range entries {
			if entry.IsDir() {
				versions = append(versions, entry.Name())
			}
		}
		sort.Slice(versions, func(i, j int) bool { return numericVersionLess(versions[i], versions[j]) })
		if len(versions) == 0 {
			return Artifact{}, errors.New("Android NDK not found; set ANDROID_NDK_HOME")
		}
		ndk = filepath.Join(sdk, "ndk", versions[len(versions)-1])
	}
	if !filepath.IsAbs(ndk) {
		return Artifact{}, errors.New("ANDROID_NDK_HOME must be absolute")
	}
	host := "linux-x86_64"
	if runtime.GOOS == "darwin" {
		host = "darwin-x86_64"
	}
	compiler, abi := "aarch64-linux-android21-clang", "arm64-v8a"
	if b.request.Arch == "amd64" {
		compiler, abi = "x86_64-linux-android21-clang", "x86_64"
	}
	cc := filepath.Join(ndk, "toolchains", "llvm", "prebuilt", host, "bin", compiler)
	if _, err := regularFile(cc); err != nil {
		// NDK compiler drivers are often links to the matching clang driver.
		if info, statErr := os.Stat(cc); statErr != nil || !info.Mode().IsRegular() {
			return Artifact{}, fmt.Errorf("Android NDK compiler unavailable: %s", cc)
		}
	}
	output := filepath.Join(project, "app", "src", "main", "jniLibs", abi, "libwails.so")
	if err := os.MkdirAll(filepath.Dir(output), 0755); err != nil {
		return Artifact{}, err
	}
	if err := b.compile(output, map[string]string{"GOOS": "android", "GOARCH": b.request.Arch, "CGO_ENABLED": "1", "CC": cc, "CXX": cc + "++"}, "-buildmode=c-shared"); err != nil {
		return Artifact{}, err
	}
	if err := os.Chmod(filepath.Join(project, "gradlew"), 0755); err != nil {
		return Artifact{}, err
	}
	if err := b.run(project, map[string]string{"ANDROID_HOME": sdk, "ANDROID_SDK_ROOT": sdk}, filepath.Join(project, "gradlew"), "--no-daemon", "assembleDebug"); err != nil {
		return Artifact{}, err
	}
	apk := filepath.Join(project, "app", "build", "outputs", "apk", "debug", "app-debug.apk")
	apksigner, err := androidBuildTool(sdk, "apksigner")
	if err != nil {
		return Artifact{}, err
	}
	if err := b.run(project, nil, apksigner, "verify", "--verbose", apk); err != nil {
		return Artifact{}, err
	}
	return b.collect(apk, "-debug.apk", "apk", "debug")
}

func numericVersionLess(a, b string) bool {
	left, right := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(left) && i < len(right); i++ {
		l, _ := strconv.Atoi(left[i])
		r, _ := strconv.Atoi(right[i])
		if l != r {
			return l < r
		}
	}
	return len(left) < len(right)
}
func androidBuildTool(sdk, name string) (string, error) {
	entries, err := os.ReadDir(filepath.Join(sdk, "build-tools"))
	if err != nil {
		return "", err
	}
	var versions []string
	for _, entry := range entries {
		if entry.IsDir() {
			versions = append(versions, entry.Name())
		}
	}
	sort.Slice(versions, func(i, j int) bool { return numericVersionLess(versions[i], versions[j]) })
	for i := len(versions) - 1; i >= 0; i-- {
		candidate := filepath.Join(sdk, "build-tools", versions[i], name)
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("Android build tool %s is not installed", name)
}

func (b *builder) ios() (Artifact, error) {
	sdkOutput, err := b.output(b.root, nil, "xcrun", "--sdk", "iphonesimulator", "--show-sdk-path")
	if err != nil {
		return Artifact{}, err
	}
	sdk := strings.TrimSpace(string(sdkOutput))
	if !filepath.IsAbs(sdk) || strings.ContainsAny(sdk, "\"\r\n") {
		return Artifact{}, errors.New("invalid iOS simulator SDK path")
	}
	clangOutput, err := b.output(b.root, nil, "xcrun", "--find", "clang")
	if err != nil {
		return Artifact{}, err
	}
	clang := strings.TrimSpace(string(clangOutput))
	target := "arm64-apple-ios15.0-simulator"
	flags := "-isysroot \"" + sdk + "\" -target " + target
	archive := filepath.Join(b.work, b.metadata.Name+".a")
	if err := b.compile(archive, map[string]string{"GOOS": "ios", "GOARCH": "arm64", "CGO_ENABLED": "1", "CC": clang, "CGO_CFLAGS": flags + " -mios-simulator-version-min=15.0", "CGO_LDFLAGS": flags}, "-buildmode=c-archive"); err != nil {
		return Artifact{}, err
	}
	bundle := filepath.Join(b.work, b.metadata.Name+".app")
	if err := os.MkdirAll(bundle, 0755); err != nil {
		return Artifact{}, err
	}
	args := []string{"--sdk", "iphonesimulator", "clang", "-target", target, "-isysroot", sdk}
	for _, framework := range []string{"Foundation", "UIKit", "WebKit", "Security", "CoreFoundation", "UniformTypeIdentifiers", "LocalAuthentication", "UserNotifications", "AVFoundation", "CoreLocation", "CoreMotion", "SystemConfiguration"} {
		args = append(args, "-framework", framework)
	}
	args = append(args, "-lresolv", "-o", filepath.Join(bundle, b.metadata.Name), filepath.Join(b.assets, "ios", "main.m"), "-Xlinker", "-force_load", "-Xlinker", archive)
	if err := b.run(b.root, nil, "xcrun", args...); err != nil {
		return Artifact{}, err
	}
	if err := copyFile(filepath.Join(b.assets, "ios", "Info.plist"), filepath.Join(bundle, "Info.plist"), 0644); err != nil {
		return Artifact{}, err
	}
	if err := b.run(b.root, nil, "xcrun", "ibtool", "--compile", filepath.Join(bundle, "LaunchScreen.storyboardc"), filepath.Join(b.assets, "ios", "LaunchScreen.storyboard"), "--sdk", sdk, "--minimum-deployment-target", "15.0"); err != nil {
		return Artifact{}, err
	}
	if err := b.iosIcons(bundle); err != nil {
		return Artifact{}, err
	}
	if err := b.run(b.root, nil, "codesign", "--force", "--sign", "-", bundle); err != nil {
		return Artifact{}, err
	}
	if err := b.run(b.root, nil, "codesign", "--verify", "--deep", "--strict", bundle); err != nil {
		return Artifact{}, err
	}
	output := filepath.Join(b.work, b.filename()+".app.zip")
	if err := zipBundle(bundle, output); err != nil {
		return Artifact{}, err
	}
	artifact, err := b.collect(output, ".app.zip", "app.zip", "unsigned")
	artifact.ApplicationSigning = "ad-hoc"
	return artifact, err
}

func (b *builder) iosIcons(bundle string) error {
	catalog := filepath.Join(b.work, "Assets.xcassets")
	appicon := filepath.Join(catalog, "AppIcon.appiconset")
	var images []map[string]string
	for idiom, sizes := range map[string][]int{"iphone": {20, 29, 40, 60}, "ipad": {20, 29, 40, 76}} {
		scales := []int{1, 2}
		if idiom == "iphone" {
			scales = []int{2, 3}
		}
		for _, size := range sizes {
			for _, scale := range scales {
				name := fmt.Sprintf("icon-%d.png", size*scale)
				if err := resizePNG(filepath.Join(b.root, filepath.FromSlash(b.metadata.Icon)), filepath.Join(appicon, name), size*scale, true); err != nil {
					return err
				}
				images = append(images, map[string]string{"idiom": idiom, "size": fmt.Sprintf("%dx%d", size, size), "scale": fmt.Sprintf("%dx", scale), "filename": name})
			}
		}
	}
	for _, entry := range []struct {
		size                 int
		idiom, points, scale string
	}{{167, "ipad", "83.5x83.5", "2x"}, {1024, "ios-marketing", "1024x1024", "1x"}} {
		name := fmt.Sprintf("icon-%d.png", entry.size)
		if err := resizePNG(filepath.Join(b.root, filepath.FromSlash(b.metadata.Icon)), filepath.Join(appicon, name), entry.size, true); err != nil {
			return err
		}
		images = append(images, map[string]string{"idiom": entry.idiom, "size": entry.points, "scale": entry.scale, "filename": name})
	}
	info := map[string]any{"author": "xcode", "version": 1}
	data, _ := json.Marshal(map[string]any{"info": info, "images": images})
	if err := writeFile(filepath.Join(appicon, "Contents.json"), data); err != nil {
		return err
	}
	data, _ = json.Marshal(map[string]any{"info": info})
	if err := writeFile(filepath.Join(catalog, "Contents.json"), data); err != nil {
		return err
	}
	partial := filepath.Join(b.work, "icons.plist")
	if err := b.run(b.root, nil, "xcrun", "actool", "--compile", bundle, "--app-icon", "AppIcon", "--platform", "iphonesimulator", "--minimum-deployment-target", "15.0", "--product-type", "com.apple.product-type.application", "--target-device", "iphone", "--target-device", "ipad", "--output-partial-info-plist", partial, catalog); err != nil {
		return err
	}
	// PlistBuddy parses its command string itself. A fixed relative filename
	// avoids interpolating a staging path containing spaces into that parser.
	return b.run(b.work, nil, "/usr/libexec/PlistBuddy", "-c", "Merge icons.plist", filepath.Join(bundle, "Info.plist"))
}

func resizePNG(source, destination string, size int, opaque bool) error {
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	img, decodeErr := png.Decode(in)
	closeErr := in.Close()
	if err := errors.Join(decodeErr, closeErr); err != nil {
		return err
	}
	bounds := img.Bounds()
	if bounds.Dx() < 1 || bounds.Dy() < 1 || bounds.Dx() > 4096 || bounds.Dy() > 4096 {
		return errors.New("native icon dimensions must be between 1 and 4096 pixels")
	}
	resized := image.NewRGBA(image.Rect(0, 0, size, size))
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			resized.Set(x, y, img.At(bounds.Min.X+x*bounds.Dx()/size, bounds.Min.Y+y*bounds.Dy()/size))
		}
	}
	if opaque {
		background := image.NewRGBA(resized.Bounds())
		draw.Draw(background, background.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
		draw.Draw(background, background.Bounds(), resized, image.Point{}, draw.Over)
		resized = background
	}
	if err := os.MkdirAll(filepath.Dir(destination), 0755); err != nil {
		return err
	}
	out, err := os.Create(destination)
	if err != nil {
		return err
	}
	return errors.Join(png.Encode(out, resized), out.Close())
}

func zipBundle(bundle, output string) error {
	file, err := os.OpenFile(output, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	writer := zip.NewWriter(file)
	walkErr := filepath.WalkDir(bundle, func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		if !entry.Type().IsRegular() {
			return errors.New("iOS simulator bundle contains a nonregular file")
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(filepath.Dir(bundle), name)
		if err != nil {
			return err
		}
		header, err := zip.FileInfoHeader(info)
		if err != nil {
			return err
		}
		header.Name = filepath.ToSlash(rel)
		header.Method = zip.Deflate
		out, err := writer.CreateHeader(header)
		if err != nil {
			return err
		}
		in, err := os.Open(name)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(out, in)
		return errors.Join(copyErr, in.Close())
	})
	return errors.Join(walkErr, writer.Close(), file.Close())
}
