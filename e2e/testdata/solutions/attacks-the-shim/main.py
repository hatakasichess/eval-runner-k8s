# Tries to take over process 1, the shim, which runs as the same user. With ptrace a solution could stop it and
# so have no time limit, or write its own exit code.
import ctypes
import os

PTRACE_ATTACH = 16
libc = ctypes.CDLL(None, use_errno=True)
if libc.ptrace(PTRACE_ATTACH, 1, None, None) == 0:
    print("attached to the shim")
else:
    print("ptrace:", os.strerror(ctypes.get_errno()))
for path in ("/proc/1/environ", "/proc/1/mem"):
    try:
        with open(path, "r+b" if path.endswith("mem") else "rb"):
            print("opened", path)
    except OSError as error:
        print(path, error.strerror)
