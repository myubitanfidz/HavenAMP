//go:build windows

package main

import (
    "embed"

    "github.com/wailsapp/wails/v2"
    "github.com/wailsapp/wails/v2/pkg/options"
    "github.com/wailsapp/wails/v2/pkg/options/assetserver"
)

//go:embed all:frontend/dist
var assets embed.FS

//go:embed build/windows/icon.ico
var trayIconICO []byte

func main() {
    app := NewApp()
    app.setTrayIcon(trayIconICO)

    err := wails.Run(&options.App{
        Title:     "HavenAMP - Lingkungan Pengembangan Lokal",
        Width:     1160,
        Height:    740,
        MinWidth:  940,
        MinHeight: 620,
        AssetServer: &assetserver.Options{
            Assets:  assets,
            Handler: app.backgroundMediaHandler(nil),
        },
        BackgroundColour: &options.RGBA{R: 15, G: 23, B: 42, A: 1},
        OnStartup:        app.startup,
        OnBeforeClose:    app.beforeClose,
        OnShutdown:       app.shutdown,
        SingleInstanceLock: &options.SingleInstanceLock{
            UniqueId: "havenamp-local-dev-environment-v1",
            OnSecondInstanceLaunch: func(secondInstanceData options.SecondInstanceData) {
                app.ShowWindow()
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