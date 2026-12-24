# Thumbnail job still starts 16 workers after we set --workers 2

The nightly thumbnail job (runThumbnail.sh, worker.py, queue.json and the
host's prod.env attached) runs on a pod with a 2 GB memory limit. It was
starting sixteen workers, each of which needs about 512 MB, and the pod was
being killed for using too much memory.

Last night's change added `--workers 2` to the wrapper's command line. The
job still reported the same sixteen-worker pool and the pod was killed again.
The support chat transcript is attached as well.

Please start the job as the wrapper does on a production host
(`python3 worker.py --workers 2 --env-file prod.env`), show which setting
decides the pool size, and check a start that fits the pod's memory limit.
