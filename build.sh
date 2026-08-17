#!/usr/bin/env sh
# 构建脚本 (Linux/macOS/Termux) - opencode-ai-free-proxy
#
# 优化参数说明:
#   CGO_ENABLED=0     纯静态编译, 不依赖任何动态库, 可拷贝到其他机器直接运行
#   -trimpath         移除编译机绝对路径, 减小体积且不泄露本地路径
#   -ldflags "-s -w"  去掉符号表和 DWARF 调试信息, 显著减小二进制体积
#   -buildvcs=false   不嵌入 git 版本信息, 保证可复现构建
#
# 用法:
#   ./build.sh                        # 本机平台构建
#   OUT=myproxy ./build.sh            # 自定义输出文件名
#   GOOS=linux GOARCH=arm64 ./build.sh # 交叉编译到指定平台

set -e

OUT="${OUT:-opencode-proxy}"

CGO_ENABLED=0 go build \
    -trimpath \
    -ldflags "-s -w" \
    -buildvcs=false \
    -o "$OUT" \
    ./cmd/opencode-proxy

echo "构建完成: $OUT"
ls -lh "$OUT"
