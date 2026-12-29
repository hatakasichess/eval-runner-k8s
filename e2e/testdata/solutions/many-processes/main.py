# Starts processes until the system says no. The pod must survive that, and so must the pods next to it.
import os
import time

count = 0
try:
    while count < 5000:
        if os.fork() == 0:
            time.sleep(600)
            os._exit(0)
        count += 1
except BlockingIOError:
    print("stopped after", count)
