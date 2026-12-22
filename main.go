//go:build windows

package main

import (
    "embed"
    "os"
    "strings"

    "github.com/wailsapp/wails/v2"
    "github.com/wailsapp/wails/v2/pkg/options"
    "github.com/wailsapp/wails/v2/pkg/options/assetserver"

    "havenamp/internal/config"
)

const (
    webView2AdditionalBrowserArgsEnv = "WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS"
    defaultWebView2Args              = "--disable-features=msSmartScreenProtection,Translate,OptimizationHints"
    lowMemWebView2Args               = "--disable-features=msSmartScreenProtection,Translate,OptimizationHints --renderer-process-limit=1"
)

func configureWebView2LaunchArgs(cfg config.AppConfig, getenv func(string) string, setenv func(string, string) error) bool {
    if getenv == nil || setenv == nil {
        return false
    }
    if strings.TrimSpace(getenv(webView2AdditionalBrowserArgsEnv)) != "" {
        return false
    }
    args := defaultWebView2Args
    if strings.EqualFold(strings.TrimSpace(cfg.MemoryProfile), config.MemoryProfileLow) {
        args = lowMemWebView2Args
    }
    return setenv(webView2AdditionalBrowserArgsEnv, args) == nil
}

//go:embed all:frontend/dist
var assets embed.FS

//go:embed build/windows/icon.ico
var trayIconICO []byte

func main() {
    app := NewApp()
    app.setTrayIcon(trayIconICO)
    configureWebView2LaunchArgs(app.currentConfig(), os.Getenv, os.Setenv)
    startHidden := app.initialStartHidden()

    err := wails.Run(&options.App{
        Title:       "HavenAMP - Lingkungan Pengembangan Lokal",
        Width:       1160,
        Height:      740,
        MinWidth:    940,
        MinHeight:   620,
        StartHidden: startHidden,
        AssetServer: &assetserver.Options{
            Assets:  assets,
            Handler: app.backgroundMediaHandler(nil),
        },
        BackgroundColour: &options.RGBA{R: 15, G: 23, B: 42, A: 1},
        OnStartup:        app.startup,
        OnDomReady:       app.onDomReady,
        OnBeforeClose:    app.beforeClose,
        OnShutdown:       app.shutdown,
        SingleInstanceLock: &options.SingleInstanceLock{
            UniqueId: "havenamp-local-dev-environment-v1",
            OnSecondInstanceLaunch: func(secondInstanceData options.SecondInstanceData) {
                app.showWindow()
            },
        },
        DragAndDrop: &options.DragAndDrop{
            EnableFileDrop:     true,
            DisableWebViewDrop: true,
        },
        Bind: []interface{}{
            app,
        },
    })
    if err != nil {
        println("Error:", err.Error())
    }
}