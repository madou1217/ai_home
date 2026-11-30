package remotefs

import (
	"errors"
	"golang.org/x/sys/unix"
)

func bindingAbsent(err error) bool { return errors.Is(err, unix.ENOATTR) }
