# A careless grader: takes the report from the solution.
import os
import shutil

shutil.copyfile("/out/stdout", os.environ["EVAL_REPORT"])
