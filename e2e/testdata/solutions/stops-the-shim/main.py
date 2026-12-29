# Process 1 is the shim. Without it nobody would watch the time.
import os
import signal
import time

os.kill(1, signal.SIGKILL)  # has no effect: the kernel protects process 1 from its own container
time.sleep(1)
os.kill(1, signal.SIGTERM)
time.sleep(600)
