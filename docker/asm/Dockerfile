# Image for analysing and assembling the ARM64 patches of the client (accounts, step 2).
# Nothing is installed on the host: capstone (disassembler), keystone (ARM64 assembler),
# pyelftools and cxxfilt (symbols), Pillow and the free font Liberation Sans (textures of the
# "Account" button).
# keystone has no Linux arm64 wheel: it is compiled here (cmake, g++), hence Python 3.10
# (its setup.py still uses distutils).
#   docker build -t bf-asm:accounts -f docker/asm/Dockerfile docker/asm
FROM python:3.10-slim

ARG DEBIAN_FRONTEND=noninteractive
RUN apt-get update \
 && apt-get install -y --no-install-recommends build-essential cmake fonts-liberation \
 && rm -rf /var/lib/apt/lists/*

RUN pip install --no-cache-dir \
      capstone==5.0.3 keystone-engine==0.9.2 pyelftools==0.31 cxxfilt==0.3.0 Pillow==11.0.0

WORKDIR /repo
