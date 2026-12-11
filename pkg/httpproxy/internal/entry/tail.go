package entry

import "io"

// tailReader 在 .part 上做「读到头就等」的读取。
type tailReader struct {
	e   *Entry
	off int64
	end int64 // -1 = 到文件尾
}

// Read 实现 io.Reader。
func (r *tailReader) Read(p []byte) (int, error) {
	for {
		r.e.mu.Lock()
		for r.off >= r.e.snap.Written && r.e.snap.State != StateReady && r.e.snap.Err == nil {
			r.e.cond.Wait()
		}
		written := r.e.snap.Written
		state := r.e.snap.State
		err := r.e.snap.Err
		f := r.e.file
		r.e.mu.Unlock()

		if err != nil {
			return 0, err
		}
		if f == nil {
			if state == StateReady {
				return 0, io.EOF
			}
			continue
		}
		if r.off < written {
			n := int64(len(p))
			if avail := written - r.off; n > avail {
				n = avail
			}
			if r.end >= 0 && r.off+n > r.end+1 {
				n = r.end + 1 - r.off
			}
			if n <= 0 {
				return 0, io.EOF
			}
			rn, rerr := f.ReadAt(p[:n], r.off)
			r.off += int64(rn)
			if rerr != nil && rerr != io.EOF {
				return rn, rerr
			}
			if rn > 0 {
				return rn, nil
			}
			continue
		}
		if state == StateReady {
			return 0, io.EOF
		}
	}
}
