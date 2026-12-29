# Only the child is over the limit. The answer comes from a process that would survive.
import subprocess
import sys

subprocess.run([sys.executable, "-c", "x = [bytearray(8 << 20) for _ in range(100)]"])
print(5)
