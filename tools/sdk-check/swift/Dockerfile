FROM swift:6.1@sha256:2f011429ef0f255f22fab7f0860c613a669b7d770ac69d2477c8d76df724288e
RUN apt-get update && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends libssl-dev libcurl4-openssl-dev zlib1g-dev && rm -rf /var/lib/apt/lists/*
