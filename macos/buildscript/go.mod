module github.com/Nullbytes-Ltd/Chicken/macos/buildscript

go 1.25.0

replace github.com/Nullbytes-Ltd/Chicken => ../..

require github.com/Nullbytes-Ltd/Chicken v0.0.0

require github.com/tetratelabs/wazero v1.12.0

require (
	github.com/Microsoft/go-winio v0.6.2 // indirect
	golang.org/x/sys v0.44.0 // indirect
)
