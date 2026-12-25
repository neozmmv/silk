# docker buildx bake                 build for this machine
# docker buildx bake release         build for amd64 and arm64
# docker buildx bake release --push  build both and push them

variable "IMAGE" {
  default = "ghcr.io/neozmmv/silk-relay"
}

variable "TAG" {
  default = "latest"
}

group "default" {
  targets = ["relay"]
}

target "relay" {
  context = "."
  tags    = ["${IMAGE}:${TAG}"]
  output  = ["type=docker"]
}

target "release" {
  context   = "."
  tags      = ["${IMAGE}:${TAG}"]
  platforms = ["linux/amd64", "linux/arm64"]
}
