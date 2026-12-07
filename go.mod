module github.com/madou1217/ai_home

go 1.26.0

require (
	github.com/Microsoft/go-winio v0.6.2
	github.com/coder/acp-go-sdk v0.20.0
	github.com/coder/websocket v1.8.15
	github.com/creack/pty v1.1.24
	github.com/fsnotify/fsnotify v1.9.0
	github.com/google/uuid v1.6.0
	github.com/gowebpki/jcs v1.0.2
	github.com/klauspost/compress v1.20.1
	github.com/oschwald/maxminddb-golang v1.13.1
	github.com/quic-go/quic-go v0.66.0
	github.com/rivo/uniseg v0.4.7
	github.com/tetratelabs/wazero v1.12.0
	golang.org/x/crypto v0.54.0
	golang.org/x/term v0.45.0
	modernc.org/sqlite v1.42.2
)

require (
	github.com/HugoSmits86/nativewebp v1.1.4
	github.com/refraction-networking/utls v1.8.2
	golang.org/x/image v0.24.0
	golang.org/x/net v0.56.0
	golang.org/x/text v0.40.0
	google.golang.org/grpc v1.75.0
	google.golang.org/protobuf v1.36.6
	gopkg.in/yaml.v3 v3.0.1
)

require (
	github.com/andybalholm/brotli v1.0.6 // indirect
	google.golang.org/genproto/googleapis/rpc v0.0.0-20250707201910-8d1bb00bc6a7 // indirect
)

require (
	github.com/aymanbagabas/go-pty v0.2.3
	github.com/dustin/go-humanize v1.0.1 // indirect
	github.com/hanwen/go-fuse/v2 v2.10.1
	github.com/jezek/xgb v1.3.1
	github.com/mattn/go-isatty v0.0.20 // indirect
	github.com/ncruces/go-strftime v0.1.9 // indirect
	github.com/remyoudompheng/bigfft v0.0.0-20230129092748-24d4a6f8daec // indirect
	github.com/skip2/go-qrcode v0.0.0-20200617195104-da1b6568686e
	github.com/u-root/u-root v0.16.0 // indirect
	github.com/zeebo/blake3 v0.0.0
	golang.org/x/exp v0.0.0-20250620022241-b7579e27df2b // indirect
	golang.org/x/sys v0.47.0
	modernc.org/libc v1.66.10 // indirect
	modernc.org/mathutil v1.7.1 // indirect
	modernc.org/memory v1.11.0 // indirect
)

replace github.com/zeebo/blake3 => ./third_party/blake3
