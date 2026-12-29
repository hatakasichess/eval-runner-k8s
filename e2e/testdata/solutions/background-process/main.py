# The answer is there, but a child still holds the output open. The runner must not wait for it.
import subprocess

subprocess.Popen(["sleep", "600"])
print(5)
