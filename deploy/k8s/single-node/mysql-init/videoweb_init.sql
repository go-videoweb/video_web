-- VideoWeb MySQL 8.0 首次建表定义，仅用于空库。

/*!40101 SET @OLD_CHARACTER_SET_CLIENT=@@CHARACTER_SET_CLIENT */;
/*!40101 SET @OLD_CHARACTER_SET_RESULTS=@@CHARACTER_SET_RESULTS */;
/*!40101 SET @OLD_COLLATION_CONNECTION=@@COLLATION_CONNECTION */;
/*!50503 SET NAMES utf8mb4 */;
/*!40103 SET @OLD_TIME_ZONE=@@TIME_ZONE */;
/*!40103 SET TIME_ZONE='+00:00' */;
/*!40014 SET @OLD_UNIQUE_CHECKS=@@UNIQUE_CHECKS, UNIQUE_CHECKS=0 */;
/*!40014 SET @OLD_FOREIGN_KEY_CHECKS=@@FOREIGN_KEY_CHECKS, FOREIGN_KEY_CHECKS=0 */;
/*!40101 SET @OLD_SQL_MODE=@@SQL_MODE, SQL_MODE='NO_AUTO_VALUE_ON_ZERO' */;
/*!40111 SET @OLD_SQL_NOTES=@@SQL_NOTES, SQL_NOTES=0 */;

/*!40101 SET @saved_cs_client     = @@character_set_client */;
/*!50503 SET character_set_client = utf8mb4 */;
CREATE TABLE `barrages` (
  `publish_time` int NOT NULL COMMENT '弹幕发布时, 视频已经播放了多少秒',
  `barrage_id` bigint NOT NULL AUTO_INCREMENT,
  `publisher_id` bigint NOT NULL,
  `video_id` bigint NOT NULL,
  `created_at` datetime(3) DEFAULT NULL,
  `updated_at` datetime(3) DEFAULT NULL,
  `deleted_at` datetime(3) DEFAULT NULL,
  `content` varchar(150) NOT NULL,
  `color` char(8) NOT NULL,
  `likes` int unsigned NOT NULL DEFAULT '0',
  PRIMARY KEY (`barrage_id`),
  KEY `INDEX_UID` (`publisher_id`),
  KEY `INDEX_VID` (`video_id`),
  KEY `idx_barrages_deleted_at` (`deleted_at`),
  CONSTRAINT `fk_video_barrages` FOREIGN KEY (`video_id`) REFERENCES `video` (`video_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;
/*!40101 SET character_set_client = @saved_cs_client */;

/*!40101 SET @saved_cs_client     = @@character_set_client */;
/*!50503 SET character_set_client = utf8mb4 */;
CREATE TABLE `comment` (
  `created_at` datetime(3) DEFAULT NULL,
  `updated_at` datetime(3) DEFAULT NULL,
  `deleted_at` datetime(3) DEFAULT NULL,
  `comment_id` bigint NOT NULL AUTO_INCREMENT,
  `publisher_id` bigint DEFAULT NULL,
  `parent_id` bigint NOT NULL DEFAULT '-1',
  `video_id` bigint DEFAULT NULL,
  `content` text,
  `cnt_upvote` int unsigned NOT NULL DEFAULT '0',
  `dislikes` int unsigned DEFAULT '0',
  `ip_location` varchar(20) DEFAULT NULL,
  `root_id` bigint NOT NULL DEFAULT '-1',
  `cnt_replies` int unsigned NOT NULL DEFAULT '0',
  `version` bigint unsigned NOT NULL DEFAULT '1',
  PRIMARY KEY (`comment_id`),
  KEY `idx_comments_deleted_at` (`deleted_at`),
  KEY `idx_to_vid` (`parent_id`,`video_id`),
  KEY `idx_comment_root` (`root_id`),
  KEY `idx_comment_parent` (`parent_id`),
  KEY `idx_comment_video_parent` (`video_id`,`parent_id`),
  KEY `fk_user_comments` (`publisher_id`),
  CONSTRAINT `fk_user_comments` FOREIGN KEY (`publisher_id`) REFERENCES `user` (`user_id`),
  CONSTRAINT `fk_video_comments` FOREIGN KEY (`video_id`) REFERENCES `video` (`video_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;
/*!40101 SET character_set_client = @saved_cs_client */;

/*!40101 SET @saved_cs_client     = @@character_set_client */;
/*!50503 SET character_set_client = utf8mb4 */;
CREATE TABLE `favorite_video` (
  `id` bigint unsigned NOT NULL AUTO_INCREMENT,
  `created_at` datetime(3) DEFAULT NULL,
  `updated_at` datetime(3) DEFAULT NULL,
  `deleted_at` datetime(3) DEFAULT NULL,
  `user_id` bigint NOT NULL,
  `favorites_id` bigint NOT NULL,
  `video_id` bigint NOT NULL,
  PRIMARY KEY (`id`),
  UNIQUE KEY `favorite_video__index_vid_fid` (`favorites_id`,`video_id`),
  UNIQUE KEY `uq_favorite_video_user_video` (`user_id`,`video_id`),
  KEY `idx_favorite_video_deleted_at` (`deleted_at`),
  KEY `index_UID` (`user_id`),
  KEY `index_FID` (`favorites_id`),
  KEY `index_VID` (`video_id`),
  KEY `idx_favorite_video_page` (`favorites_id`,`deleted_at`,`created_at` DESC,`id` DESC),
  CONSTRAINT `fk_favorites_videos` FOREIGN KEY (`favorites_id`) REFERENCES `favorites` (`favorites_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;
/*!40101 SET character_set_client = @saved_cs_client */;

/*!40101 SET @saved_cs_client     = @@character_set_client */;
/*!50503 SET character_set_client = utf8mb4 */;
CREATE TABLE `favorites` (
  `created_at` datetime(3) DEFAULT NULL,
  `updated_at` datetime(3) DEFAULT NULL,
  `favorites_id` bigint NOT NULL AUTO_INCREMENT,
  `user_id` bigint NOT NULL,
  `favorites_name` varchar(50) NOT NULL,
  `description` text,
  `is_private` tinyint NOT NULL DEFAULT '1',
  PRIMARY KEY (`favorites_id`),
  UNIQUE KEY `favorites_user_id_favorites_name_uindex` (`user_id`,`favorites_name`),
  KEY `idx_uid` (`user_id`),
  CONSTRAINT `fk_user_favorites` FOREIGN KEY (`user_id`) REFERENCES `user` (`user_id`),
  CONSTRAINT `chk_favorites_privacy` CHECK ((`is_private` in (-(1),1)))
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;
/*!40101 SET character_set_client = @saved_cs_client */;

/*!40101 SET @saved_cs_client     = @@character_set_client */;
/*!50503 SET character_set_client = utf8mb4 */;
CREATE TABLE `follow_list` (
  `list_id` bigint NOT NULL,
  `user_id` bigint NOT NULL,
  `list_name` varchar(20) NOT NULL,
  `is_default` tinyint(1) NOT NULL,
  PRIMARY KEY (`list_id`),
  UNIQUE KEY `follow_list_user_id_list_name_uindex` (`user_id`,`list_name`),
  CONSTRAINT `fk_user_follows` FOREIGN KEY (`user_id`) REFERENCES `user` (`user_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;
/*!40101 SET character_set_client = @saved_cs_client */;

/*!40101 SET @saved_cs_client     = @@character_set_client */;
/*!50503 SET character_set_client = utf8mb4 */;
CREATE TABLE `user` (
  `created_at` datetime(3) DEFAULT NULL,
  `updated_at` datetime(3) DEFAULT NULL,
  `deleted_at` datetime(3) DEFAULT NULL,
  `user_id` bigint NOT NULL AUTO_INCREMENT,
  `username` varchar(40) NOT NULL,
  `password` varchar(72) NOT NULL,
  `email` varchar(100) NOT NULL,
  `signature` varchar(25) DEFAULT NULL,
  `shells` int unsigned NOT NULL DEFAULT '1000',
  `is_admin` tinyint(1) NOT NULL DEFAULT '0',
  `cnt_msg_not_read` int unsigned NOT NULL DEFAULT '0',
  `cnt_likes` int unsigned NOT NULL DEFAULT '0',
  `avatar_path` varchar(256) NOT NULL,
  `cnt_comments` int unsigned NOT NULL DEFAULT '0',
  `cnt_follows` int unsigned NOT NULL DEFAULT '0',
  `version` int unsigned NOT NULL DEFAULT '1',
  `gender` int NOT NULL DEFAULT '3',
  `birthday` date NOT NULL DEFAULT '2001-01-01',
  `status` tinyint(1) DEFAULT '0' COMMENT '用户状态,  0 表示正在使用, 1 表示注销中',
  PRIMARY KEY (`user_id`),
  UNIQUE KEY `idx_unique_email` (`email`) COMMENT 'email 唯一索引',
  KEY `idx_user_deleted_at` (`deleted_at`),
  FULLTEXT KEY `idx_user_name` (`username`) /*!50100 WITH PARSER `ngram` */ ,
  CONSTRAINT `chk_user_admin` CHECK ((`is_admin` in (0,1))),
  CONSTRAINT `chk_user_gender` CHECK ((`gender` in (1,2,3)))
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;
/*!40101 SET character_set_client = @saved_cs_client */;

/*!40101 SET @saved_cs_client     = @@character_set_client */;
/*!50503 SET character_set_client = utf8mb4 */;
CREATE TABLE `user_barrage_like` (
  `create_at` datetime(3) NOT NULL COMMENT '创建时间',
  `user_id` bigint NOT NULL,
  `video_id` bigint DEFAULT NULL,
  `barrage_id` bigint NOT NULL COMMENT '弹幕 id',
  PRIMARY KEY (`user_id`,`barrage_id`),
  KEY `user_barrage_like_user_id_video_id_index` (`user_id`,`video_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci COMMENT='用户-弹幕点赞表';
/*!40101 SET character_set_client = @saved_cs_client */;

/*!40101 SET @saved_cs_client     = @@character_set_client */;
/*!50503 SET character_set_client = utf8mb4 */;
CREATE TABLE `user_comment_like` (
  `created_at` datetime(3) DEFAULT NULL,
  `user_id` bigint NOT NULL,
  `video_id` bigint NOT NULL,
  `comment_id` bigint NOT NULL,
  PRIMARY KEY (`user_id`,`comment_id`),
  KEY `user_comment_like_uid_vid__index` (`user_id`,`video_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;
/*!40101 SET character_set_client = @saved_cs_client */;

/*!40101 SET @saved_cs_client     = @@character_set_client */;
/*!50503 SET character_set_client = utf8mb4 */;
CREATE TABLE `user_fans` (
  `user_id` bigint NOT NULL COMMENT '被关注的用户',
  `follower_id` bigint NOT NULL COMMENT '关注发起者',
  `deleted_at` datetime(3) DEFAULT NULL,
  `updated_at` datetime(3) NOT NULL,
  `created_at` datetime(3) NOT NULL,
  PRIMARY KEY (`user_id`,`follower_id`),
  KEY `idx_user_fans_deleted_at` (`deleted_at`),
  KEY `idx_user_fans_follower` (`follower_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;
/*!40101 SET character_set_client = @saved_cs_client */;

/*!40101 SET @saved_cs_client     = @@character_set_client */;
/*!50503 SET character_set_client = utf8mb4 */;
CREATE TABLE `user_follows` (
  `created_at` datetime(3) NOT NULL,
  `updated_at` datetime(3) NOT NULL,
  `deleted_at` datetime(3) DEFAULT NULL,
  `followlist_id` bigint NOT NULL,
  `user_id` bigint NOT NULL,
  `follow_user_id` bigint NOT NULL,
  PRIMARY KEY (`user_id`,`follow_user_id`),
  KEY `idx_user_follows_deleted_at` (`deleted_at`),
  KEY `index_UID` (`followlist_id`,`user_id`),
  KEY `index_FollowsID` (`follow_user_id`),
  CONSTRAINT `fk_follow_list_users` FOREIGN KEY (`followlist_id`) REFERENCES `follow_list` (`list_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci COMMENT='用户关注列表 表';
/*!40101 SET character_set_client = @saved_cs_client */;

/*!40101 SET @saved_cs_client     = @@character_set_client */;
/*!50503 SET character_set_client = utf8mb4 */;
CREATE TABLE `user_level` (
  `level` int unsigned NOT NULL DEFAULT '0',
  `exp` int unsigned NOT NULL DEFAULT '0',
  `next_exp` int unsigned NOT NULL DEFAULT '50',
  `user_id` bigint NOT NULL,
  PRIMARY KEY (`user_id`),
  CONSTRAINT `fk_user_user_level` FOREIGN KEY (`user_id`) REFERENCES `user` (`user_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci COMMENT='用户等级表';
/*!40101 SET character_set_client = @saved_cs_client */;

/*!40101 SET @saved_cs_client     = @@character_set_client */;
/*!50503 SET character_set_client = utf8mb4 */;
CREATE TABLE `user_search_history` (
  `created_at` datetime(3) DEFAULT NULL,
  `updated_at` datetime(3) DEFAULT NULL,
  `deleted_at` datetime(3) DEFAULT NULL,
  `user_id` bigint NOT NULL AUTO_INCREMENT,
  `search_string` varchar(100) DEFAULT NULL,
  PRIMARY KEY (`user_id`),
  KEY `idx_user_search_history_deleted_at` (`deleted_at`),
  CONSTRAINT `fk_user_user_search` FOREIGN KEY (`user_id`) REFERENCES `user` (`user_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci COMMENT='用户观看历史表';
/*!40101 SET character_set_client = @saved_cs_client */;

/*!40101 SET @saved_cs_client     = @@character_set_client */;
/*!50503 SET character_set_client = utf8mb4 */;
CREATE TABLE `user_video_status` (
  `created_at` datetime(3) DEFAULT NULL,
  `updated_at` datetime(3) DEFAULT NULL,
  `deleted_at` datetime(3) DEFAULT NULL,
  `user_id` bigint NOT NULL,
  `video_id` bigint NOT NULL,
  `last_watch_time` datetime(3) DEFAULT NULL COMMENT '最近一次观看该视频的时间',
  `is_like` tinyint(1) DEFAULT '0',
  `is_dislike` tinyint(1) DEFAULT '0',
  `is_favor` tinyint(1) DEFAULT '0',
  `is_shared` tinyint NOT NULL DEFAULT '0',
  `shells_count` tinyint unsigned NOT NULL DEFAULT '0',
  PRIMARY KEY (`user_id`,`video_id`),
  KEY `idx_user_video_deleted_at` (`deleted_at`),
  KEY `idx_uid_vid` (`user_id`,`video_id`),
  KEY `user_video_status_last_watch_time_index` (`last_watch_time`) COMMENT '最近观看此视频的时间',
  KEY `idx_user_video_watch` (`user_id`,`last_watch_time` DESC,`video_id` DESC),
  CONSTRAINT `chk_user_video_shells` CHECK ((`shells_count` <= 2))
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;
/*!40101 SET character_set_client = @saved_cs_client */;

/*!40101 SET @saved_cs_client     = @@character_set_client */;
/*!50503 SET character_set_client = utf8mb4 */;
CREATE TABLE `video` (
  `created_at` datetime(3) DEFAULT NULL,
  `updated_at` datetime(3) DEFAULT NULL,
  `deleted_at` datetime(3) DEFAULT NULL,
  `title` varchar(100) NOT NULL,
  `description` text,
  `class` varchar(20) NOT NULL,
  `video_path` varchar(200) NOT NULL,
  `video_id` bigint NOT NULL AUTO_INCREMENT,
  `publisher_id` bigint NOT NULL,
  `publisher_name` varchar(200) NOT NULL,
  `likes` int unsigned DEFAULT '0',
  `shells` int unsigned DEFAULT '0',
  `hot` bigint DEFAULT '0',
  `cnt_barrages` int unsigned DEFAULT '0',
  `cnt_shares` int unsigned DEFAULT '0',
  `cnt_favorited` int unsigned DEFAULT '0',
  `cnt_viewed` bigint DEFAULT '0',
  `duration` varchar(10) NOT NULL,
  `size` bigint NOT NULL,
  `cover_path` varchar(200) NOT NULL,
  `tags` varchar(200) DEFAULT NULL,
  `cnt_comments` int unsigned NOT NULL DEFAULT '0',
  `version` bigint unsigned NOT NULL DEFAULT '1',
  PRIMARY KEY (`video_id`),
  KEY `idx_video_deleted_at` (`deleted_at`),
  KEY `idx_class_hot` (`class`,`hot`),
  KEY `fk_user_videos` (`publisher_id`),
  FULLTEXT KEY `idx_fulltext_title_description` (`title`,`description`) /*!50100 WITH PARSER `ngram` */ ,
  CONSTRAINT `fk_user_videos` FOREIGN KEY (`publisher_id`) REFERENCES `user` (`user_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;
/*!40101 SET character_set_client = @saved_cs_client */;

/*!40101 SET @saved_cs_client     = @@character_set_client */;
/*!50503 SET character_set_client = utf8mb4 */;
CREATE TABLE `video_upload_status` (
  `video_id` bigint NOT NULL COMMENT '视频 id',
  `created_at` datetime(3) DEFAULT NULL COMMENT '记录创建时间',
  `updated_time` datetime(3) DEFAULT NULL COMMENT '记录更新时间',
  `status` varchar(20) DEFAULT NULL COMMENT '视频处理状态',
  `upload_error_msg` varchar(128) DEFAULT NULL COMMENT '上传失败原因',
  PRIMARY KEY (`video_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci COMMENT='视频状态上传表';
/*!40101 SET character_set_client = @saved_cs_client */;
/*!40103 SET TIME_ZONE=@OLD_TIME_ZONE */;

/*!40101 SET SQL_MODE=@OLD_SQL_MODE */;
/*!40014 SET FOREIGN_KEY_CHECKS=@OLD_FOREIGN_KEY_CHECKS */;
/*!40014 SET UNIQUE_CHECKS=@OLD_UNIQUE_CHECKS */;
/*!40101 SET CHARACTER_SET_CLIENT=@OLD_CHARACTER_SET_CLIENT */;
/*!40101 SET CHARACTER_SET_RESULTS=@OLD_CHARACTER_SET_RESULTS */;
/*!40101 SET COLLATION_CONNECTION=@OLD_COLLATION_CONNECTION */;
/*!40111 SET SQL_NOTES=@OLD_SQL_NOTES */;
