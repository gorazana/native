package native

import "github.com/gorazana/core/module"

func targetFiles() module.TargetMetadata {
	return module.TargetMetadata{Files: []module.TargetFileMetadata{
		{Source: "stubs/cmd/native-assets/main.go.stub", Destination: "cmd/native-assets/main.go", Template: true},
		{Source: "stubs/cmd/native/main.go.stub", Destination: "cmd/native/main.go", Template: true},
		{Source: "stubs/cmd/native/main_ios.go.stub", Destination: "cmd/native/main_ios.go", Template: true},
		{Source: "stubs/cmd/native/main_android.go.stub", Destination: "cmd/native/main_android.go", Template: true},
		{Source: "stubs/config/native_target.go.stub", Destination: "config/native_target.go", Template: true},
		{Source: "stubs/internal/nativeinit/init.go.stub", Destination: "internal/nativeinit/init.go", Template: true},
		{Source: "stubs/internal/nativeassets/assets.go.stub", Destination: "internal/nativeassets/assets.go", Template: true},
		{Source: "stubs/internal/nativeassets/data/README.stub", Destination: "internal/nativeassets/data/README.txt", Template: true},
		{Source: "stubs/Taskfile.native.yml.stub", Destination: "Taskfile.native.yml", Template: true},
		{Source: "stubs/build/native/config.yml.stub", Destination: "build/native/config.yml", Template: true},
		{Source: "stubs/build/native/manifest.json.stub", Destination: "build/native/manifest.json", Template: true},
		{Source: "stubs/build/native/settings.example.json.stub", Destination: "build/native/settings.example.json", Template: true},
		{Source: "stubs/NATIVE.md.stub", Destination: "NATIVE.md", Template: true},
		{Source: "stubs/build/native/icons/application.svg", Destination: "build/native/icons/application.svg", Template: false},
		{Source: "stubs/build/native/icons/installer.svg", Destination: "build/native/icons/installer.svg", Template: false},
		{Source: "stubs/build/native/icons/tray.svg", Destination: "build/native/icons/tray.svg", Template: false},
		{Source: "stubs/build/native/package.json.stub", Destination: "build/native/package.json", Template: true},
		{Source: "stubs/build/native/contract.json.stub", Destination: "build/native/contract.json", Template: true},
		{Source: "stubs/build/native/android/NativeStorage.java", Destination: "build/native/android/NativeStorage.java", Template: false},
		{Source: "stubs/build/native/icons/application.png", Destination: "build/native/icons/application.png", Template: false},
	}}
}
