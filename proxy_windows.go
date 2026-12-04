//go:build windows

package main

import "golang.org/x/sys/windows/registry"

func readWinProxy() (enable uint32, server, override string) {
	k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Internet Settings`, registry.QUERY_VALUE)
	if err != nil {
		return 0, "", ""
	}
	defer k.Close()
	e, _, _ := k.GetIntegerValue("ProxyEnable")
	server, _, _ = k.GetStringValue("ProxyServer")
	override, _, _ = k.GetStringValue("ProxyOverride")
	return uint32(e), server, override
}
