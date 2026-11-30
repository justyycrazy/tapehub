package providers

var remoteProviderNames = []string{"akshare", "baostock", "tqsdk"}

func RemoteProviderNames() []string {
	return append([]string(nil), remoteProviderNames...)
}
