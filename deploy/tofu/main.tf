# quick-ticket: single-node deployment in a Canadian AWS region.
#
# One EC2 instance runs `qt serve` (+ Caddy for TLS) with the data directory on a
# dedicated EBS volume. The server writes periodic consistent snapshots, which a
# systemd timer ships to an S3 bucket in the same region.
#
# Validated with `tofu validate` (OpenTofu 1.9.1). Not yet planned/applied
# against a real account.

terraform {
  required_version = ">= 1.8"
  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "~> 5.80"
    }
  }
}

provider "aws" {
  region = var.region
}

data "aws_vpc" "default" {
  default = true
}

data "aws_subnets" "default" {
  filter {
    name   = "vpc-id"
    values = [data.aws_vpc.default.id]
  }
  filter {
    name   = "availability-zone"
    values = [var.availability_zone]
  }
}

data "aws_ami" "debian" {
  most_recent = true
  owners      = ["136693071363"] # Debian
  filter {
    name   = "name"
    values = ["debian-12-${var.arch}-*"]
  }
}

resource "aws_security_group" "qt" {
  name        = "${var.name}-sg"
  description = "quick-ticket HTTPS"
  vpc_id      = data.aws_vpc.default.id

  ingress {
    description = "HTTPS"
    from_port   = 443
    to_port     = 443
    protocol    = "tcp"
    cidr_blocks = var.allowed_cidrs
  }
  ingress {
    description = "ACME HTTP-01"
    from_port   = 80
    to_port     = 80
    protocol    = "tcp"
    cidr_blocks = ["0.0.0.0/0"]
  }
  egress {
    from_port   = 0
    to_port     = 0
    protocol    = "-1"
    cidr_blocks = ["0.0.0.0/0"]
  }
}

resource "aws_s3_bucket" "backups" {
  bucket_prefix = "${var.name}-backups-"
}

resource "aws_s3_bucket_versioning" "backups" {
  bucket = aws_s3_bucket.backups.id
  versioning_configuration {
    status = "Enabled"
  }
}

resource "aws_s3_bucket_server_side_encryption_configuration" "backups" {
  bucket = aws_s3_bucket.backups.id
  rule {
    apply_server_side_encryption_by_default {
      sse_algorithm = "aws:kms"
    }
  }
}

resource "aws_s3_bucket_public_access_block" "backups" {
  bucket                  = aws_s3_bucket.backups.id
  block_public_acls       = true
  block_public_policy     = true
  ignore_public_acls      = true
  restrict_public_buckets = true
}

resource "aws_s3_bucket_lifecycle_configuration" "backups" {
  bucket = aws_s3_bucket.backups.id
  rule {
    id     = "expire-old-versions"
    status = "Enabled"
    filter {}
    noncurrent_version_expiration {
      noncurrent_days = var.backup_retention_days
    }
  }
  # Each snapshot has a unique name, so it never becomes a noncurrent
  # version; expire current objects too or the bucket grows forever.
  rule {
    id     = "expire-snapshots"
    status = "Enabled"
    filter {
      prefix = "snapshots/"
    }
    expiration {
      days = var.backup_retention_days
    }
  }
}

data "aws_iam_policy_document" "assume" {
  statement {
    actions = ["sts:AssumeRole"]
    principals {
      type        = "Service"
      identifiers = ["ec2.amazonaws.com"]
    }
  }
}

data "aws_iam_policy_document" "backups" {
  statement {
    actions   = ["s3:PutObject", "s3:GetObject", "s3:DeleteObject"]
    resources = ["${aws_s3_bucket.backups.arn}/*"]
  }
  statement {
    actions   = ["s3:ListBucket"]
    resources = [aws_s3_bucket.backups.arn]
  }
}

resource "aws_iam_role" "qt" {
  name_prefix        = "${var.name}-"
  assume_role_policy = data.aws_iam_policy_document.assume.json
}

resource "aws_iam_role_policy" "backups" {
  role   = aws_iam_role.qt.id
  policy = data.aws_iam_policy_document.backups.json
}

resource "aws_iam_role_policy_attachment" "ssm" {
  role       = aws_iam_role.qt.name
  policy_arn = "arn:aws:iam::aws:policy/AmazonSSMManagedInstanceCore"
}

resource "aws_iam_instance_profile" "qt" {
  name_prefix = "${var.name}-"
  role        = aws_iam_role.qt.name
}

# Data volume. io2 gives the lowest fsync latency on EBS, which bounds
# write latency with --sync full; gp3 is cheaper.
resource "aws_ebs_volume" "data" {
  availability_zone = var.availability_zone
  size              = var.data_volume_gb
  type              = var.data_volume_type
  iops              = var.data_volume_type == "gp3" ? 6000 : var.data_volume_iops
  throughput        = var.data_volume_type == "gp3" ? 250 : null
  encrypted         = true
  tags = {
    Name = "${var.name}-data"
  }
}

resource "aws_instance" "qt" {
  ami                    = data.aws_ami.debian.id
  instance_type          = var.instance_type
  subnet_id              = data.aws_subnets.default.ids[0]
  vpc_security_group_ids = [aws_security_group.qt.id]
  iam_instance_profile   = aws_iam_instance_profile.qt.name

  metadata_options {
    http_tokens = "required"
  }
  root_block_device {
    volume_size = 20
    encrypted   = true
  }
  user_data = templatefile("${path.module}/cloud-init.yaml.tftpl", {
    image         = var.image
    domain        = var.domain
    backup_bucket = aws_s3_bucket.backups.bucket
    region        = var.region
    sync_mode     = var.sync_mode
  })
  user_data_replace_on_change = true

  tags = {
    Name = var.name
  }
}

resource "aws_volume_attachment" "data" {
  device_name = "/dev/sdf"
  volume_id   = aws_ebs_volume.data.id
  instance_id = aws_instance.qt.id
}

resource "aws_eip" "qt" {
  instance = aws_instance.qt.id
  domain   = "vpc"
}
