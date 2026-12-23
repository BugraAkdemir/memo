# ONNX Runtime pods for macOS and iOS

The `vad` plugin (Live Mode voice detection) depends on `onnxruntime-objc 1.22.0`,
which needs `onnxruntime-c 1.22.0`. Since late November 2026 Microsoft's
`download.onnxruntime.ai` serves neither archive (404, wrong TLS certificate), so
`pod install` fails for everyone and the 5.2.0 macOS/iOS builds broke.

`vad` only uses ONNX Runtime's **C API through FFI** (API version 14), which newer
releases still provide. Both Podfiles therefore point at these local podspecs:

- `onnxruntime-c.podspec.json` — ONNX Runtime **1.24.2**. The archive is a mirror on
  Hugging Face; its SHA-256 (`f7100a99…600b54`) is the one Microsoft's ONNX Runtime
  maintainer published for this release in the onnxruntime-swift-package-manager
  repository (commit `357ec527`), and CocoaPods refuses the file if it differs.
- `onnxruntime-objc.podspec.json` — a stand-in that satisfies `vad`'s `= 1.22.0` pin
  and only pulls in `onnxruntime-c` (the Objective-C wrapper is not used).

ONNX Runtime is a static library and `vad` looks it up by name in the running program.
No code refers to it since the wrapper is gone, so the linker would leave it out and
Live Mode could not listen. `user_target_xcconfig` in `onnxruntime-c.podspec.json` names
its entry point (`-u _OrtGetApiBase`), and both build workflows check the finished
program for it.

1.24.2 needs macOS 14.0, so Memo's macOS minimum is 14.0 since 5.2.0 (iOS stays 15.1).

Remove this override when `vad` moves to an ONNX Runtime whose archive is downloadable.
