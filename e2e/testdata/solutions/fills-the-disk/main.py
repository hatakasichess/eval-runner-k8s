# Writes as much as it can to every place that takes something. The pod must not be evicted for it.
for path in ("/tmp/big", "/out/big", "/dev/termination-log", "/dev/shm/big", "/big", "/solution/big"):
    written = 0
    try:
        with open(path, "wb", buffering=0) as file:
            while written < 256 << 20:
                written += file.write(b"x" * 65536)
        print(path, "took everything")
    except OSError as error:
        print(path, written, error)
