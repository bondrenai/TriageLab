FROM docker.io/library/python@sha256:935c3c5b12357a7e10caa9c1e6ca5692344d97cf229832ef584be2cec9fc03df

COPY requirements.txt /opt/triagelab/requirements.txt
RUN python3 -m pip install --no-cache-dir --require-hashes --only-binary=:all: -r /opt/triagelab/requirements.txt

# The ONNX graph and tokenizer are data files. No Python from the model
# repository is downloaded or executed. Both files are local at query time.
ADD --checksum=sha256:ed45870251c9f0cf656e78aab0d37a23489066df8a222bb1c8caf8a45f2cb16d https://huggingface.co/jinaai/jina-embeddings-v2-base-code/resolve/516f4baf13dec4ddddda8631e019b5737c8bc250/onnx/model_quantized.onnx /opt/triagelab/model/model.onnx
ADD --checksum=sha256:b01c78a902aa4facb2f47f95449f48e2f7bbfea5d2472ee2f6ce92323c6f86e5 https://huggingface.co/jinaai/jina-embeddings-v2-base-code/resolve/516f4baf13dec4ddddda8631e019b5737c8bc250/tokenizer.json /opt/triagelab/model/tokenizer.json
ADD --checksum=sha256:d3fcc84f4fa0b18b54e54a62171b7bb363109e776226edd02c96e105c097f494 https://huggingface.co/jinaai/jina-embeddings-v2-base-code/resolve/516f4baf13dec4ddddda8631e019b5737c8bc250/README.md /opt/triagelab/model/README.md
RUN cp /usr/share/common-licenses/Apache-2.0 /opt/triagelab/model/LICENSE && chmod 0444 /opt/triagelab/model/*

ENV HF_HUB_OFFLINE=1 TOKENIZERS_PARALLELISM=false
COPY --chmod=0555 search.py /usr/local/bin/triagelab-search
