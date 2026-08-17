@echo off
rem 构建脚本 (Windows) - opencode-ai-free-proxy
rem 优化参数说明与 build.sh 一致:
rem   CGO_ENABLED=0     纯静态编译, 无动态库依赖
rem   -trimpath         移除编译机路径, 减小体积
rem   -ldflags "-s -w"  去掉符号表和调试信息, 减小体积
rem   -buildvcs=false   不嵌入 git 版本信息, 可复现构建
rem 用法:
rem   build.bat                    本机平台构建
rem   set OUT=myproxy.exe && build.bat   自定义输出文件名
rem   set GOOS=linux && set GOARCH=amd64 && build.bat   交叉编译

setlocal
set OUT=%OUT: =%
if "%OUT%"=="" set OUT=opencode-proxy.exe

set CGO_ENABLED=0
go build -trimpath -ldflags "-s -w" -buildvcs=false -o %OUT% .\cmd\opencode-proxy
if errorlevel 1 (
    echo 构建失败, 错误码: %errorlevel%
    exit /b 1
)

echo 构建完成: %OUT%
dir %OUT%
