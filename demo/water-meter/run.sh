#!/bin/sh
# Runs the original grade.sh on a copy of the code: the pod has a read-only file system, and the patch comes in a
# folder instead of a single file.
set -eu
cp -r /app /tmp/app
sed -e 's#^cd /app$#cd /tmp/app#' -e 's# /patch # /solution/patch #g' /grader/grade.sh > /tmp/grade.sh
exec sh /tmp/grade.sh
