package winfilter

import (
	"errors"
	"io"
	"os"

	"github.com/Nullbytes-Ltd/Chicken/internal/job"
)

// FileSet owns all read locks until the last byte has been consumed.
type FileSet struct {
	io.Reader
	Size  int
	files []*os.File
}

func (s *FileSet) Close() {
	for _, f := range s.files {
		f.Close()
	}
	s.files = nil
}

func OpenFiles(paths []string, limit int) (*FileSet, error) {
	if len(paths) == 0 || len(paths) > job.MaxFilterFiles {
		return nil, errors.New("invalid filter file count")
	}
	set := new(FileSet)
	var files []io.Reader
	var sizes []int64
	var infos []os.FileInfo
	for _, path := range paths {
		f, err := ReadRegular(path)
		if err != nil {
			set.Close()
			return nil, err
		}
		set.files = append(set.files, f)
		info, err := f.Stat()
		if err != nil {
			set.Close()
			return nil, err
		}
		for _, prior := range infos {
			if os.SameFile(info, prior) {
				set.Close()
				return nil, errors.New("duplicate filter file")
			}
		}
		infos = append(infos, info)
		files = append(files, f)
		sizes = append(sizes, info.Size())
	}
	var err error
	set.Reader, set.Size, err = job.JoinFilterFiles(files, sizes, limit)
	if err != nil {
		set.Close()
		return nil, err
	}
	return set, nil
}
