# docker buildx bake                 build for this machine
# docker buildx bake release         build for amd64 and arm64
#
# Local names, so that a build is never mistaken for the published image.

variable "IMAGE" {
  default = "silk-relay"
}

variable "TAG" {
  default = "local"
}

# Shown on the relay's root page.
variable "VERSION" {
  default = "dev"
}

group "default" {
  targets = ["relay"]
}

target "relay" {
  context = "."
  args = { VERSION = VERSION }
  tags    = ["${IMAGE}:${TAG}"]
  output  = ["type=docker"]
}

target "release" {
  context   = "."
  args = { VERSION = VERSION }
  tags      = ["${IMAGE}:${TAG}"]
  platforms = ["linux/amd64", "linux/arm64"]
}
