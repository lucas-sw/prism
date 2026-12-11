package contract

// Bus 是 server 看到的编排层。
type Bus interface {
	Get(key string) (EntryReader, bool)
}
